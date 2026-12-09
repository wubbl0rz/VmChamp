package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// baseRef is the base image p's machine is made of, with what s takes
// over from the host.
func baseRef(p *project.Project, s *settings.Settings) string {
	_, hash := plan.BaseDockerfile(p, s.Linux(), s.Image(), vmBase(s))
	return plan.BaseImage(hash)
}

// baseOwner is engine.Base.Owner for p's user and s's Linux, the kind of
// base (a vm's or a container's) and its variant (s's timezone and
// locale, plan.BaseVariant): a new base replaces the records of the same
// owner only, so projects with another timezone or locale keep theirs.
func baseOwner(p *project.Project, s *settings.Settings) string {
	o := plan.BaseUser(p) + "/" + s.Linux().Name
	if vmBase(s) {
		o += "/" + plan.BaseKindVM
	}
	return o + "/" + plan.BaseVariant(s.Image())
}

// vmBase tells whether s's machine boots a VM base (plan.BaseDockerfile's
// vm): one made of a disk (Caps.Artifact; the vm backend).
func vmBase(s *settings.Settings) bool {
	return engine.CapsOf(s.Backend).Artifact == engine.ArtifactDisk
}

// vmDiskOptions are the base disk's options for s's Linux.
func vmDiskOptions(s *settings.Settings) engine.MkdiskOptions {
	return engine.MkdiskOptions{Ext4Opts: s.Linux().Ext4Opts(), Resolved: s.Linux().Resolved()}
}

// ensureVMDisk gives b, the record of image ref, its disk (made in the
// builder of c if it has none) and records it. Making it lets go of the
// host's engine (engine.MakeVMBase): c.cli is not to be used after it.
func ensureVMDisk(ctx context.Context, t *ui.Task, c *engineConn, s *settings.Settings, ref string, b engine.Base, replace bool) (engine.Base, error) {
	if _, ok := engine.VMBaseOf(b); ok {
		return b, nil
	}
	t.Phase("making the disk")
	disk, err := c.vm.MakeVMBase(ctx, ref, b.ID, vmDiskOptions(s))
	if err != nil {
		return engine.Base{}, err
	}
	b.Disk, b.Via = disk, c.vm.Via
	if err := engine.SetBase(c.engine, ref, b, replace); err != nil {
		return engine.Base{}, err
	}
	return b, nil
}

// baseSource is where a new machine comes from: a vm machine from the
// base disk (disk), a container from the image in the engine.
type baseSource struct {
	base   engine.Base
	engine string             // the engine base is recorded under (engine.BaseEngine)
	disk   engine.VMBaseFiles // the vm backend's: the disk its overlay is on (the base's, a layer's)
	image  string             // a container's image: the base's ref, a layer's (layerSource)
	layer  string             // the key of the features' layer it is of, "" none
}

// labels are the labels a machine of src gets for what it is made of:
// hash and the base image ref's.
func (src *baseSource) labels(hash, ref string) map[string]string {
	l := map[string]string{plan.HashLabel: hash, imageLabel: src.base.ID, builtLabel: src.base.Built, refLabel: ref}
	maps.Copy(l, madeByLabels())
	if src.engine != "" {
		l[engineLabel] = src.engine
	}
	if src.layer != "" {
		l[plan.LayerLabel] = src.layer
	}
	return l
}

// findBase finds the base image ref for a new machine of p: for vm the
// base disk of the newest recorded image (of any engine), without the
// engine; else the image in the engine (cli), built first if it is not
// there (and for vm its disk made). A container is always of the
// engine's image. Before the engine it takes the base's lock (lock) and
// looks again: a run that built it meanwhile recorded it.
func findBase(ctx context.Context, t *ui.Task, lock func() error, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, ref string) (*baseSource, error) {
	recorded := func() *baseSource {
		if eng, b, ok := engine.NewestBase(ref); ok && vmBase(s) {
			if f, ok := engine.VMBaseOf(b); ok {
				return &baseSource{base: b, engine: eng, disk: f}
			}
		}
		return nil
	}
	if src := recorded(); src != nil {
		return src, nil
	}
	// Again once it is this run's: another may have made it meanwhile.
	if err := lock(); err != nil {
		return nil, err
	}
	if src := recorded(); src != nil {
		return src, nil
	}
	c, err := cli()
	if err != nil {
		return nil, err
	}
	img, err := engine.Image(c.cli, ref)
	if err != nil {
		return nil, err
	}
	var b engine.Base
	if img == nil {
		t.Phase("building the image")
		if b, err = buildBase(ctx, t, c, p, s); err != nil {
			return nil, err
		}
	} else {
		b = baseRecord(p, s, img)
		if old, ok := engine.LookupBase(c.engine, ref); ok && old.ID == b.ID {
			b.Snoozed = old.Snoozed // start records b again after the stream
			b.Disk, b.Via = old.Disk, old.Via
			b.From, b.Local = old.From, old.Local
		} else {
			// Built by an older vmchamp, or its record is gone.
			if err := engine.SetBase(c.engine, ref, b, false); err != nil {
				t.Warn("recording the image: %v", err)
			}
		}
	}
	if vmBase(s) {
		if b, err = ensureVMDisk(ctx, t, c, s, ref, b, false); err != nil {
			return nil, err
		}
		f, _ := engine.VMBaseOf(b)
		return &baseSource{base: b, engine: c.engine, disk: f}, nil
	}
	return &baseSource{base: b, engine: c.engine, image: ref}, nil
}

// baseRecord is the engine.Base of img, p's base image for s.
func baseRecord(p *project.Project, s *settings.Settings, img *docker.Image) engine.Base {
	return engine.Base{ID: img.ID, Built: img.Created.UTC().Format(time.RFC3339), Owner: baseOwner(p, s)}
}

// fromText is what status says of the distro image base b was built
// from: verbose its digest, and always if the pull had failed.
func fromText(b engine.Base, verbose bool) string {
	switch {
	case b.From == "":
		return ""
	case b.Local:
		return " · from the local " + b.From + " (the pull had failed: vmchamp self rebuild)"
	case verbose:
		return " · from " + b.From
	}
	return ""
}

// offerRebuild asks, before start uses ref's base image, whether to rebuild
// it once it is older than baseMaxAge: yes builds it now (a machine of the
// old one is then outdated, replaceReasons; it returns the new image's ID), no asks again at the next start,
// w not before baseMaxAge has passed; ans answerYes (start --yes) is the
// answer y, answerNo (--no) n with the hint, without a terminal to ask
// (nor either) an error names --yes and --no. Without a record
// of the base (an older vmchamp built it) or with m running, which a new
// image would not reach, it only hints at vmchamp self rebuild. The
// record is that of m's engine (machineBase), without m the newest of any
// engine.
func offerRebuild(ctx context.Context, t *ui.Task, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, ref string, m *engine.Machine, ans answer) (string, error) {
	var (
		eng string
		b   engine.Base
		ok  bool
	)
	if m != nil {
		eng, b, ok = machineBase(m, ref)
	} else {
		eng, b, ok = engine.NewestBase(ref)
	}
	if !ok && m != nil {
		b.Built = m.Labels[builtLabel]
	}
	built, stale := staleSince(b, time.Now())
	if !stale {
		return "", nil
	}
	if !ok || (m != nil && m.Running()) || ans == answerNo {
		t.Hint("the image was built %s · %s for fresh packages", ui.Ago(built), ui.Cyan(rebuildCommand(s)))
		return "", nil
	}
	q := fmt.Sprintf("The image was built %s. Rebuild it now with fresh packages?", ui.Ago(built))
	a := "y"
	if ans != answerYes {
		if !canAsk() {
			return "", wouldAsk("start", q, "--yes or --no")
		}
		var err error
		if a, err = askRebuild(ctx, t, q); err != nil {
			return "", err
		}
	}
	switch a {
	case "y":
		c, err := cli()
		if err != nil {
			return "", err
		}
		t.Phase("building the image")
		nb, err := buildBase(ctx, t, c, p, s)
		return nb.ID, err
	case "w":
		b.Snoozed = time.Now().UTC().Format(time.RFC3339)
		if err := engine.SetBase(eng, ref, b, false); err != nil {
			t.Warn("recording not to ask again: %v", err)
		}
	}
	return "", nil
}

// staleSince returns when b was built, and whether start offers to rebuild it
// at now: it is older than baseMaxAge, and start was not told to wait within
// the last baseMaxAge.
func staleSince(b engine.Base, now time.Time) (time.Time, bool) {
	built, err := time.Parse(time.RFC3339, b.Built)
	if err != nil || now.Sub(built) <= baseMaxAge {
		return built, false
	}
	if w, err := time.Parse(time.RFC3339, b.Snoozed); err == nil && now.Sub(w) < baseMaxAge {
		return built, false
	}
	return built, true
}

// askRebuild asks q, offerRebuild's or offerNewerBase's question, until
// it gets y, n (also an empty line) or w.
func askRebuild(ctx context.Context, t *ui.Task, q string) (string, error) {
	defer t.Ask()()
	q += " " + ui.Dim("(w: don't ask for 7 days)")
	for {
		a, err := ui.Ask(ctx, stdin, os.Stdout, q, "y/N/w")
		if err != nil {
			return "", err
		}
		switch strings.ToLower(a) {
		case "y", "yes", "j", "ja":
			return "y", nil
		case "y/n/w", "n", "no", "nein":
			return "n", nil
		case "w":
			return "w", nil
		}
		fmt.Println("    " + ui.Dim("y, n or w"))
	}
}

// baseMaxAge is how old a base image gets before start offers to rebuild it,
// for the packages of the day.
const baseMaxAge = 7 * 24 * time.Hour

// buildBase builds p's base image for s from scratch, pulling the distro's
// image first so that it is fresh too, and records it (engine.SetBase),
// in place of the user's other bases of that Linux, kind and variant
// (baseOwner). On a terminal it shows on t's line, with verbose its whole
// output instead. The previous image of the tag goes if nothing uses it
// any more (RemoveIfUntagged), and so do the tags of the user's other
// bases of that Linux, kind and variant.
func buildBase(ctx context.Context, t *ui.Task, c *engineConn, p *project.Project, s *settings.Settings) (engine.Base, error) {
	d, cli := s.Linux(), c.cli
	logPath, err := p.BuildLogFile()
	if err != nil {
		return engine.Base{}, err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return engine.Base{}, err
	}
	log, err := os.Create(logPath)
	if err != nil {
		return engine.Base{}, err
	}
	defer log.Close()
	sp := t.Spinner()
	if verbose && sp != nil {
		defer t.Pause()()
		sp = nil
	}

	df, hash := plan.BaseDockerfile(p, d, s.Image(), vmBase(s))
	ref := plan.BaseImage(hash)
	old, err := engine.Image(cli, ref)
	if err != nil {
		return engine.Base{}, err
	}
	oldFrom, err := engine.Image(cli, d.From)
	if err != nil {
		return engine.Base{}, err
	}
	pulled := true
	if err := engine.Pull(ctx, cli, d.From, sp, t.Out()); err != nil {
		if ctx.Err() != nil {
			return engine.Base{}, ctx.Err()
		}
		// Offline, say: build from what the engine has, if anything.
		pulled = false
		if oldFrom == nil {
			t.Warn("%v, and there is no local %s to build from", err, d.From)
		} else {
			t.Warn("%v: building from the local %s (%s), which may lack the latest security updates; %s once the pull works", err, d.From, engine.ImageAge(oldFrom, d.From), ui.Cyan(rebuildCommand(s)))
		}
	}
	err = engine.Build(ctx, cli, engine.BuildOptions{
		// The base takes nothing from the context: a scratch machine has none.
		Dockerfile: df, Context: cmp.Or(p.Dir, os.TempDir()), OutRef: ref,
		WorkingDir: plan.WorkDir,
		Log:        log, LogPath: logsCommand(p, "build"), Verbose: verbose, Spinner: sp, Out: t.Out(),
	})
	if err != nil {
		return engine.Base{}, err
	}
	img, err := engine.Image(cli, ref)
	if err != nil {
		return engine.Base{}, err
	}
	if img == nil {
		return engine.Base{}, fmt.Errorf("%s is gone right after the build", ref)
	}
	b := baseRecord(p, s, img)
	if from, err := engine.Image(cli, d.From); err == nil && from != nil {
		b.From = cmp.Or(engine.RepoDigest(from, d.From), from.ID)
	}
	b.Local = !pulled
	kind := "!" + plan.BaseKindLabel
	if vmBase(s) {
		kind = plan.BaseKindLabel + "=" + plan.BaseKindVM
	} else if err := engine.SetBase(c.engine, ref, b, true); err != nil {
		return engine.Base{}, err
	}
	// The clean-up only goes to the log. Before a vm's disk: making it
	// lets go of the host's engine (MakeVMBase).
	if old != nil && old.ID != img.ID {
		engine.RemoveIfUntagged(ctx, cli, old.ID, log)
	}
	// The user's bases of an older vmchamp (other base instructions) of
	// the same variant: a machine's image of one may still sit on it,
	// which then only loses its tag. Those of another timezone or locale
	// are other projects' (baseOwner), they stay.
	variant := plan.BaseVariantLabel + "=" + plan.BaseVariant(s.Image())
	engine.RemoveTags(ctx, cli, plan.BaseRepo, ref, []string{plan.BaseUserLabel + "=" + plan.BaseUser(p), plan.BaseDistroLabel + "=" + d.Name, kind, variant}, log)
	// The features' layers of the bases that went (those a container
	// uses stay).
	engine.PruneLayerImages(ctx, cli, log)
	// The distro image the pull moved d.From away from; last, after the
	// bases built on it. Still tagged (no newer one) or a parent of
	// another image, the engine keeps it.
	if oldFrom != nil {
		engine.RemoveIfUntagged(ctx, cli, oldFrom.ID, log)
	}
	if vmBase(s) {
		return ensureVMDisk(ctx, t, c, s, ref, b, true)
	}
	return b, nil
}
