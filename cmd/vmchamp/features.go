package main

// The setting features=: built-in and user features (project.FeaturesDir),
// and the cached layer a new machine starts from, found by prekey or built
// once under its own lock.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// projectFeatures returns s's features with their catalog and the user's
// readable features (user, which go into every machine). A missing or
// broken feature s names is an error; other broken ones only warn.
func projectFeatures(s *settings.Settings) (fs plan.FeatureSet, cat map[string]*guest.Feature, user map[string][]byte, warn, err error) {
	b, err := guest.Builtin()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	dir, err := project.FeaturesDir()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	u, uerr := guest.LoadUserFeatures(dir, b)
	cat = guest.CatalogWith(b, u)
	user = map[string][]byte{}
	for n, f := range u {
		user[n] = f.Raw()
	}
	fs, err = newFeatureSet(cat, s.FeatureNames())
	if err != nil && uerr != nil {
		// The missing one may be the broken one: say why.
		return nil, nil, nil, nil, fmt.Errorf("%w\n%v", err, uerr)
	}
	return fs, cat, user, uerr, err
}

// layerSource is src with fs's cached layer on top, built first if
// missing; src itself without features. fresh (start --recreate) builds a
// new layer even if one fits, for fresh packages.
func layerSource(ctx context.Context, t *ui.Task, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, src *baseSource, fs plan.FeatureSet, cat map[string]*guest.Feature, fresh bool) (*baseSource, error) {
	if len(fs) == 0 {
		return src, nil
	}
	prekey := plan.LayerPrekey(src.base.ID, fs)
	unlock, err := engine.LockLayer(ctx, t.Log(), prekey, strings.Join(fs.Names(), " "))
	if err != nil {
		return nil, err
	}
	defer unlock()
	out := *src
	if vmBase(s) {
		var have []layerChoice
		for _, l := range engine.VMLayersOf(prekey) {
			if !fresh {
				have = append(have, layerChoice{key: l.Layer.Key, sources: l.Layer.Sources, target: l.Layer.Target})
			}
		}
		if key, ok := chooseLayer(t, have, fs, cat); ok {
			for _, l := range engine.VMLayersOf(prekey) {
				if l.Layer.Key == key {
					out.disk, out.layer = l.Files, key
					return &out, nil
				}
			}
		}
		t.Phase("installing the features %s", strings.Join(fs.Names(), " "))
		log, done, err := layerLog(p)
		if err != nil {
			return nil, err
		}
		defer done()
		t0 := time.Now()
		w, resume := layerOut(t, log)
		var sp *ui.Spinner // verbose: the output itself on the terminal
		if !verbose {
			sp = t.Spinner()
		}
		l, err := engine.BuildVMLayer(ctx, engine.VMLayerOptions{
			Base: src.disk, BaseName: filepath.Base(src.disk.Dir), Prekey: prekey, Features: fs.Names(),
			User: p.User, Script: plan.LayerScript(p.User, layerKind(s), fs), CPUs: s.CPUs, MemMiB: s.MemMiB, Arch: s.Arch, Log: w, Spinner: sp,
			Fresh: fresh,
		})
		resume()
		if err != nil {
			return nil, fmt.Errorf("the features' layer (%s): %w", logsCommand(p, "build"), err)
		}
		ui.Sub(t.Log(), "installed the features %s in %s, cached for every project with them", strings.Join(fs.Names(), " "), ui.Dur(time.Since(t0)))
		out.disk, out.layer = l.Files, l.Layer.Key
		return &out, nil
	}
	c, err := cli()
	if err != nil {
		return nil, err
	}
	if !fresh {
		imgs, err := engine.LayerImagesOf(ctx, c.cli, prekey)
		if err != nil {
			return nil, err
		}
		var have []layerChoice
		for _, img := range imgs {
			var srcs map[string]string
			_ = json.Unmarshal([]byte(img.Labels[plan.LayerSourcesLabel]), &srcs)
			have = append(have, layerChoice{key: img.Labels[plan.LayerLabel], sources: srcs, target: img.Labels[plan.LayerTargetLabel]})
		}
		if key, ok := chooseLayer(t, have, fs, cat); ok {
			out.image, out.layer = plan.LayerImage(key), key
			return &out, nil
		}
	}
	title := "installing the features " + strings.Join(fs.Names(), " ")
	t.Phase("%s", title)
	log, done, err := layerLog(p)
	if err != nil {
		return nil, err
	}
	defer done()
	sp := t.Spinner()
	if verbose && sp != nil {
		defer t.Pause()()
		sp = nil
	}
	t0 := time.Now()
	ref, err := engine.BuildLayerImage(ctx, c.cli, engine.LayerImageOptions{
		Base: out.image, BaseID: src.base.ID, Prekey: prekey, Script: plan.LayerScript(p.User, layerKind(s), fs), Title: title,
		Context: cmp.Or(p.Dir, os.TempDir()), Log: log, LogPath: logsCommand(p, "build"), Verbose: verbose, Spinner: sp,
	})
	if err != nil {
		return nil, fmt.Errorf("the features' layer: %w", err)
	}
	ui.Sub(t.Log(), "installed the features %s in %s, cached for every project with them", strings.Join(fs.Names(), " "), ui.Dur(time.Since(t0)))
	out.image, out.layer = ref, strings.TrimPrefix(ref, plan.LayerRepo+":")
	return &out, nil
}

// layerChoice is an existing layer: key, its features' sources and its
// distro (plan.TargetText).
type layerChoice struct {
	key, target string
	sources     map[string]string
}

// chooseLayer picks from have (newest first) the layer whose feature
// sources match a fresh probe on the host; the newest if the probe fails
// (e.g. no network); false if none fits.
func chooseLayer(t *ui.Task, have []layerChoice, fs plan.FeatureSet, cat map[string]*guest.Feature) (string, bool) {
	if len(have) == 0 {
		return "", false
	}
	if len(have[0].sources) == 0 {
		return have[0].key, true
	}
	osr, ok := plan.ParseTargetText(have[0].target)
	if !ok {
		return have[0].key, true
	}
	target := guest.ParseOSRelease(osr)
	now, err := guest.ProbeSources(cat, fs.Names(), target)
	if err != nil {
		ui.Sub(t.Log(), "kept the cached features' layer: %v", err)
		return have[0].key, true
	}
	for _, h := range have {
		if mapsEqual(h.sources, now) {
			return h.key, true
		}
	}
	return "", false
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// layerLog appends a layer build's output to the project's build log.
func layerLog(p *project.Project) (io.Writer, func(), error) {
	path, err := p.BuildLogFile()
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, err
	}
	return f, func() { f.Close() }, nil
}

// layerOut is log, plus the terminal with --verbose (progress line paused
// until resume).
func layerOut(t *ui.Task, log io.Writer) (w io.Writer, resume func()) {
	if !verbose {
		return log, func() {}
	}
	return io.MultiWriter(log, os.Stdout), t.Pause()
}

// layerKind is the kind of s's machine as its layers' scripts get it
// (VMCHAMP_KIND): vm or container.
func layerKind(s *settings.Settings) string {
	if vmBase(s) {
		return plan.InfoKindVM
	}
	return plan.InfoKindContainer
}

func featuresText(s *settings.Settings) string {
	if s.Features == "" {
		return "none"
	}
	return strings.Join(s.FeatureNames(), ", ")
}

// newFeatureSet is the plan.FeatureSet of names in cat; unknown names are
// an error.
func newFeatureSet(cat map[string]*guest.Feature, names []string) (plan.FeatureSet, error) {
	var fs plan.FeatureSet
	var unknown []string
	for _, n := range slices.Compact(slices.Sorted(slices.Values(names))) {
		f, ok := cat[n]
		if !ok {
			unknown = append(unknown, n)
			continue
		}
		fs = append(fs, plan.FeatureRef{Name: n, Hash: f.Hash, Raw: f.Raw(), Engine: guest.EngineVersion})
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("no feature %s: vmchamp features lists them (yours: vmchamp features new)", strings.Join(unknown, ", "))
	}
	return fs, nil
}

// containerPrivs: user namespaces only if a feature needs them;
// no_new_privs without sudo unless a feature needs setuid helpers.
func containerPrivs(s *settings.Settings, cat map[string]*guest.Feature) (userns, noNewPrivs bool) {
	userns, setuid := guest.Needs(cat, s.FeatureNames())
	return userns, s.NoSudo && !setuid
}
