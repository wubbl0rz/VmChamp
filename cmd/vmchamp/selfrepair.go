package main

// vmchamp self repair: vmchamp's own parts on this host set up anew,
// never a machine or a project: the vm tools extracted anew, the ssh
// Include, the builder vm, build containers a killed build left, and
// what older vmchamps left: files, project images and package caches.

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// selfRepairFlags returns the flag set of self repair and its --yes.
func selfRepairFlags() (fl *flag.FlagSet, yes *bool) {
	fl = newFlags("self repair")
	yes = fl.Bool("yes", false, "remove what it found without asking (for scripts, without a\nterminal too)")
	return fl, yes
}

// repairPart is one of vmchamp's parts as repair found (and set) it.
type repairPart struct {
	label  string
	detail string
	// remove, if not "", is what goes for it after asking: "the builder
	// vm (4.2 GiB)"; do removes it and says how it went.
	remove string
	do     func(ctx context.Context) (string, error)
}

// repairEnv is what repair looks at and changes; tests replace it.
type repairEnv struct {
	assets   func(ctx context.Context) (engine.VMAssetsRepair, error)
	include  func() (runcfg.IncludeState, error)
	builder  func() (ok bool, size int64)
	unbuild  func(ctx context.Context) error // removes the builder vm
	orphans  func(ctx context.Context) ([]orphanSet, error)
	leftover func(ctx context.Context) []check.Leftover
	remove   func(ctx context.Context, path string) error
	// old are the images and package caches of older vmchamps on the
	// host's engine (nil: none, or no engine); nil: not looked for.
	old func(ctx context.Context) (*oldImages, error)
}

// oldImages are what older vmchamps left on the host's engine: their
// project images and saved states (plan.LegacyImageLabel,
// plan.LegacyStateRepo), n of them taking size, and package caches
// (plan.OldCaches); rm removes them.
type oldImages struct {
	n      int
	size   int64
	caches []string
	rm     func(ctx context.Context) error
}

// hostOldImages are the oldImages on the host's engine; nil if there are
// none or no engine answers.
func hostOldImages(ctx context.Context) (*oldImages, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli, err := engine.NewClient(cctx)
	if err != nil {
		return nil, nil // none, or not answering: nothing of it to remove now
	}
	o := &oldImages{}
	imgs, err := cli.ListImages(docker.ListImagesOptions{Context: cctx})
	if err != nil {
		return nil, err
	}
	for _, img := range imgs {
		state := slices.ContainsFunc(img.RepoTags, func(t string) bool {
			return strings.HasPrefix(engine.ShortTag(t), plan.LegacyStateRepo+":")
		})
		if img.Labels[plan.LegacyImageLabel] != "" || state {
			o.n++
			o.size += img.Size
		}
	}
	if vols, err := cli.ListVolumes(docker.ListVolumesOptions{Context: cctx}); err == nil {
		for _, v := range vols {
			if slices.Contains(plan.OldCaches, v.Name) {
				o.caches = append(o.caches, v.Name)
			}
		}
	}
	if o.n == 0 && len(o.caches) == 0 {
		return nil, nil
	}
	o.rm = func(ctx context.Context) error {
		engine.RemoveTags(ctx, cli, "", "", []string{plan.LegacyImageLabel}, io.Discard)
		engine.RemoveTags(ctx, cli, plan.LegacyStateRepo, "", nil, io.Discard)
		for _, v := range o.caches {
			if err := engine.RemoveVolume(ctx, cli, v); err != nil {
				return err
			}
		}
		return nil
	}
	return o, nil
}

// what is o in words: "6 old project images (7.2 GiB), package caches
// vmchamp-apt-cache".
func (o *oldImages) what() string {
	var parts []string
	if o.n > 0 {
		parts = append(parts, fmt.Sprintf("%d old project %s (%s)", o.n, plural(o.n, "image"), ui.Bytes(o.size)))
	}
	if len(o.caches) > 0 {
		parts = append(parts, "package "+plural(len(o.caches), "cache")+" "+strings.Join(o.caches, ", "))
	}
	return strings.Join(parts, ", ")
}

// orphanSet are the build containers OrphanBuilds found on one engine.
type orphanSet struct {
	engine string // for the line: its endpoint
	builds []engine.OrphanBuild
	rm     func(engine.OrphanBuild) error
}

// hostRepairEnv is repairEnv of this host, home the user's.
func hostRepairEnv(home string) repairEnv {
	return repairEnv{
		assets:  engine.RepairVMAssets,
		include: func() (runcfg.IncludeState, error) { return runcfg.FixInclude(home) },
		builder: func() (bool, int64) {
			if !engine.HasQBuilder() {
				return false, 0
			}
			return true, engine.QBuilderUsage()
		},
		unbuild: func(ctx context.Context) error {
			unlock, err := engine.Lock(ctx, io.Discard, engine.EngineQBuilder)
			if err != nil {
				return err
			}
			defer unlock()
			return engine.DeleteQBuilder(ctx)
		},
		orphans: hostOrphans,
		leftover: func(ctx context.Context) []check.Leftover {
			mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
			ms, msErr, _ := installedMachines(mctx)
			cancel()
			var ls []check.Leftover
			for _, l := range check.FindLeftovers(&check.Env{Ctx: ctx, Home: home, Machines: ms, MachinesErr: msErr}, false) {
				if slices.Contains(check.RepairKinds, l.Kind) && len(l.Paths) > 0 {
					ls = append(ls, l)
				}
			}
			return ls
		},
		remove: removeHome,
		old:    hostOldImages,
	}
}

// hostOrphans are the build containers left behind on the host's
// engines vmchamp knows (the default, those of the projects' settings),
// each engine once.
func hostOrphans(ctx context.Context) ([]orphanSet, error) {
	registerSavedEngines()
	var sets []orphanSet
	seen := map[string]bool{}
	for _, ep := range engine.KnownEndpoints() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cli, err := engine.NewClientAt(cctx, ep)
		if err != nil {
			cancel()
			continue // not there, not answering: nothing of it to remove now
		}
		id, err := engine.EngineID(cli)
		if err != nil || seen[id] {
			cancel()
			continue
		}
		seen[id] = true
		obs, err := engine.OrphanBuilds(cctx, cli)
		cancel()
		if err != nil || len(obs) == 0 {
			continue
		}
		sets = append(sets, orphanSet{engine: ep.Host, builds: obs, rm: func(o engine.OrphanBuild) error { return engine.RemoveOrphanBuild(cli, o) }})
	}
	return sets, nil
}

// selfRepair is vmchamp self repair [--yes]: it sets up vmchamp's own
// parts anew; machines and projects it never touches. At once: the vm
// tools of this vmchamp extracted anew and checked against their sums
// (not while a vm machine runs from them: then only checked), the ssh
// Include at the top of ~/.ssh/config. After asking (--yes: without):
// the builder vm removed (the next vm build sets it up anew), build
// containers a killed build left, the files of older vmchamps and ssh
// entries of gone machines (check.RepairKinds).
func selfRepair(ctx context.Context, args []string) error {
	fl, yes := selfRepairFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	engine.SetLockOwner("self repair")
	return runRepair(ctx, hostRepairEnv(home), home, *yes, ui.Interactive(), stdin, os.Stdout)
}

// runRepair is self repair on env, asking on in and out (interactive)
// unless yes.
func runRepair(ctx context.Context, env repairEnv, home string, yes, interactive bool, in *bufio.Reader, out io.Writer) error {
	var parts []repairPart
	var errs []string
	fail := func(label string, err error) {
		parts = append(parts, repairPart{label: label, detail: ui.Red("failed") + ui.Aside(err.Error())})
		errs = append(errs, label)
	}

	if r, err := env.assets(ctx); err != nil {
		fail("vm tools", err)
	} else {
		parts = append(parts, repairPart{label: "vm tools", detail: assetsText(r, home)})
	}
	if state, err := env.include(); err != nil {
		fail("ssh Include", err)
	} else {
		parts = append(parts, repairPart{label: "ssh Include", detail: includeText(state)})
	}
	if ok, size := env.builder(); ok {
		parts = append(parts, repairPart{
			label:  "builder vm",
			detail: engine.QBuilderName + " (" + ui.Bytes(size) + ")" + ui.Aside("the next vm build sets it up anew"),
			remove: "the builder vm (" + ui.Bytes(size) + ")",
			do: func(ctx context.Context) (string, error) {
				return "removed the builder vm", env.unbuild(ctx)
			},
		})
	} else {
		parts = append(parts, repairPart{label: "builder vm", detail: ui.Dim("none · the next vm build sets it up")})
	}
	sets, err := env.orphans(ctx)
	switch {
	case err != nil:
		fail("build containers", err)
	case len(sets) == 0:
		parts = append(parts, repairPart{label: "build containers", detail: ui.Dim("none left by a killed build")})
	default:
		for _, s := range sets {
			var ids []string
			for _, o := range s.builds {
				ids = append(ids, shortID(o.ID))
			}
			n := len(s.builds)
			parts = append(parts, repairPart{
				label:  "build containers",
				detail: fmt.Sprintf("%d left by a killed build", n) + ui.Aside(s.engine+", "+strings.Join(ids, ", ")),
				remove: fmt.Sprintf("%d %s", n, plural(n, "build container")),
				do: func(ctx context.Context) (string, error) {
					for _, o := range s.builds {
						if err := s.rm(o); err != nil {
							return "", err
						}
					}
					return fmt.Sprintf("removed %d %s", n, plural(n, "build container")), nil
				},
			})
		}
	}
	if env.old != nil {
		switch o, err := env.old(ctx); {
		case err != nil:
			fail("old images", err)
		case o == nil:
			parts = append(parts, repairPart{label: "old images", detail: ui.Dim("none of older vmchamps")})
		default:
			parts = append(parts, repairPart{
				label:  "old images",
				detail: o.what() + ui.Aside("older vmchamps made them, none uses them"),
				remove: o.what(),
				do: func(ctx context.Context) (string, error) {
					return "removed " + o.what(), o.rm(ctx)
				},
			})
		}
	}
	if ls := env.leftover(ctx); len(ls) == 0 {
		parts = append(parts, repairPart{label: "leftovers", detail: ui.Dim("no files of older vmchamps, no ssh entries of gone machines")})
	} else {
		for _, l := range ls {
			parts = append(parts, repairPart{
				label:  "leftovers",
				detail: ui.Clean(l.Label) + ui.Aside(ui.Clean(l.Detail)),
				remove: ui.Clean(l.Label),
				do: func(ctx context.Context) (string, error) {
					for _, p := range l.Paths {
						if err := env.remove(ctx, p); err != nil {
							return "", err
						}
					}
					return "removed " + ui.Clean(l.Label), nil
				},
			})
		}
	}

	var removals []repairPart
	var kv ui.KVList
	for _, p := range parts {
		kv.Add(p.label, "%s", p.detail)
		if p.remove != "" {
			removals = append(removals, p)
		}
	}
	kv.Write(out)
	if len(removals) > 0 {
		var what []string
		for _, p := range removals {
			what = append(what, p.remove)
		}
		ok := yes
		switch {
		case yes:
		case !interactive:
			fmt.Fprintf(out, "\nkept %s%s\n", strings.Join(what, ", "), ui.Aside("no terminal to ask"))
			ui.Problem(out, ui.KindHint, "to remove them without asking", "vmchamp self repair --yes")
		default:
			var err error
			if ok, err = ui.Confirm(ctx, in, out, "remove "+strings.Join(what, ", ")+"?", false); err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(out, "nothing removed")
			}
		}
		if ok {
			for _, p := range removals {
				done, err := p.do(ctx)
				if err != nil {
					ui.Error(out, fmt.Errorf("%s: %w", p.label, err))
					errs = append(errs, p.label)
					continue
				}
				fmt.Fprintln(out, done)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("not repaired: %s", strings.Join(errs, ", "))
	}
	return nil
}

// assetsText is repair's line of the vm tools, r what RepairVMAssets did.
func assetsText(r engine.VMAssetsRepair, home string) string {
	if !r.Embedded {
		return ui.Dim("none in this vmchamp · the vm backend uses the host's qemu and virtiofsd (vmchamp self status checks them)")
	}
	was := ""
	switch r.Was {
	case "":
		was = "the copy was fine"
	case "missing":
		was = "there was none"
	default:
		was = "the copy was damaged: " + r.Was
	}
	if r.InUse {
		if r.Was == "" {
			return "checked, fine" + ui.Aside("in use by a running vm machine or vmchamp, not extracted anew")
		}
		return ui.Yellow(was) + ui.Aside("in use by a running vm machine or vmchamp: stop them (vmchamp stop), then vmchamp self repair again")
	}
	return "extracted anew into " + tildeHome(r.Dir, home) + " and checked" + ui.Aside(was)
}

// includeText is repair's line of the ssh Include, state what it was.
func includeText(state runcfg.IncludeState) string {
	switch state {
	case runcfg.IncludeMissing:
		return "added at the top of ~/.ssh/config" + ui.Aside("it was missing")
	case runcfg.IncludeLate:
		return "moved to the top of ~/.ssh/config" + ui.Aside("it was "+state.String())
	}
	return "at the top of ~/.ssh/config"
}
