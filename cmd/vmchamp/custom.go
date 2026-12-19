package main

// A project's custom setup (package custom) at a start: its run_layer
// into a layer of the project's own on the features' layer
// (customLayerSource), its run_user in the machine once per version of
// it (runCustomUser). The file is the host's (project.CustomFile),
// vmchamp setup edits it (editCustom).

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/custom"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// projectCustom is p's custom setup: its text ("" without a file) and
// what it reads as (the Template's without a file). A file the machine
// could reach, or one that does not parse, is an error.
func projectCustom(p *project.Project) (string, custom.Script, error) {
	path, err := p.SafeCustomFile()
	if err != nil {
		return "", custom.Script{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", custom.Script{}, err
	}
	sc, err := custom.Read(path)
	return string(b), sc, err
}

// customEnv is what the custom setup's functions get for stage (layer,
// user) in a machine of p with s (guest.ScriptEnv; ID and VERSION_ID
// the script takes from the machine's os-release itself).
func customEnv(p *project.Project, user string, s *settings.Settings, stage string) []string {
	env := []string{"VMCHAMP_STAGE=" + stage}
	for _, e := range guest.ScriptEnv(guest.FamilyOf(s.Linux().Name), layerKind(s), user, "", "") {
		if !strings.HasPrefix(e, "ID=") && !strings.HasPrefix(e, "VERSION_ID=") {
			env = append(env, e)
		}
	}
	return append(env, "VMCHAMP_SUDO="+yesNoWord(!s.NoSudo), "VMCHAMP_PROJECT="+p.Name)
}

func yesNoWord(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// customChanged is why m is outdated for the custom setup: its
// run_layer (layerHash, custom.Hash) is not the one m was made with.
func customChanged(m *engine.Machine, layerHash string) []string {
	if m.Labels[plan.CustomLabel] == layerHash {
		return nil
	}
	return []string{"the run_layer of the custom setup changed"}
}

// customLog opens p's custom log (vmchamp logs --custom), appended to,
// with a line that says what follows.
func customLog(p *project.Project, what string) (io.Writer, func(), error) {
	path, err := p.CustomLogFile()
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
	fmt.Fprintf(f, "\n=== %s %s\n", time.Now().Format(time.DateTime), what)
	return f, func() { f.Close() }, nil
}

// customLayerSource is src with p's custom layer on it (built first if
// there is none of this run_layer), for a new machine of p: without a
// run_layer (custom.Empty) src. ref is the base image's (a container's
// without features: its image). fresh (start --recreate): a new one.
func customLayerSource(ctx context.Context, t *ui.Task, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, src *baseSource, ref string, sc custom.Script, fresh bool) (*baseSource, error) {
	hash := custom.Hash(sc.LayerBody)
	if hash == "" {
		return src, nil
	}
	owner, err := p.CustomFile()
	if err != nil {
		return nil, err
	}
	prekey := plan.CustomLayerPrekey(cmp.Or(src.layer, src.base.ID), hash, p.Key(), p.User, s.NoSudo)
	unlock, err := engine.LockLayer(ctx, t.Log(), prekey, "custom")
	if err != nil {
		return nil, err
	}
	defer unlock()
	out := *src
	script := plan.CustomLayerScript(custom.Function(custom.Layer, sc.LayerBody), customEnv(p, p.User, s, "layer"))
	const title = "running the run_layer of the custom setup"
	if vmBase(s) {
		if have := engine.VMLayersOf(prekey); len(have) > 0 && !fresh {
			out.disk, out.layer = have[0].Files, have[0].Layer.Key
			return &out, nil
		}
		t.Phase("%s", title)
		log, done, err := customLog(p, "run_layer (layer build)")
		if err != nil {
			return nil, err
		}
		defer done()
		t0 := time.Now()
		w, resume := layerOut(t, log)
		var sp *ui.Spinner
		if !verbose {
			sp = t.Spinner()
		}
		l, err := engine.BuildVMLayer(ctx, engine.VMLayerOptions{
			Base: src.disk, BaseName: filepath.Base(src.disk.Dir), Prekey: prekey, Features: []string{"custom"},
			User: p.User, Script: script, CPUs: s.CPUs, MemMiB: s.MemMiB, Arch: s.Arch, Log: w, Spinner: sp,
			Fresh: fresh, What: "the run_layer of the custom setup", Owner: owner,
		})
		resume()
		if err != nil {
			return nil, fmt.Errorf("%w\n(the whole output: vmchamp logs --custom; vmchamp setup edits the custom setup)", err)
		}
		ui.Sub(t.Log(), "ran the run_layer of the custom setup in %s, cached for this project", ui.Dur(time.Since(t0)))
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
		if len(imgs) > 0 {
			out.image, out.layer = imgs[0].Ref, imgs[0].Labels[plan.LayerLabel]
			return &out, nil
		}
	}
	t.Phase("%s", title)
	log, done, err := customLog(p, "run_layer (layer build)")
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
	built, err := engine.BuildLayerImage(ctx, c.cli, engine.LayerImageOptions{
		Base: cmp.Or(src.image, ref), BaseID: src.base.ID, Prekey: prekey, Script: script, Title: title,
		Labels:  map[string]string{plan.CustomOwnerLabel: p.Key()},
		Context: cmp.Or(p.Dir, os.TempDir()), Log: log, LogPath: "vmchamp logs --custom", Verbose: verbose, Spinner: sp,
	})
	if err != nil {
		return nil, fmt.Errorf("the run_layer of the custom setup: %w\n(vmchamp setup edits the custom setup)", err)
	}
	// This project's older ones: no cache any more (a container on one
	// keeps its image, untagged).
	engine.RemoveTags(ctx, c.cli, plan.LayerRepo, built, []string{plan.CustomOwnerLabel + "=" + p.Key(), engine.SetupFilter()}, t.Log())
	ui.Sub(t.Log(), "ran the run_layer of the custom setup in %s, cached for this project", ui.Dur(time.Since(t0)))
	out.image, out.layer = built, strings.TrimPrefix(built, plan.LayerRepo+":")
	return &out, nil
}

// runCustomUser runs p's run_user in its running machine m as the
// machine's user, unless it ran in this version there already (and
// passed). It fails: a warning on t, start goes on, the next start
// runs it again. Its output goes to the custom log; the host records
// how it went (CustomStateFile, for status).
func runCustomUser(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine, sc custom.Script) {
	hash := custom.Hash(sc.UserBody)
	if hash == "" {
		return
	}
	user := userOf(p, m)
	script := plan.CustomUserScript(user, custom.Function(custom.User, sc.UserBody), hash, customEnv(p, user, s, "user"))
	// Quick when it ran already: the line changes only if it runs.
	var out bytes.Buffer
	if err := engine.BackendOf(m).Exec(ctx, t.Log(), m.Name, engine.ExecOptions{
		Command: []string{"sh", "-c", "grep -qx " + shq.Quote(hash+" done") + " " + plan.CustomStateFile}, Stdout: &out, Stderr: &out,
	}); err == nil {
		recordCustomState(p, hash, "done")
		return
	}
	t.Phase("running the run_user of the custom setup")
	log, done, err := customLog(p, "run_user")
	if err != nil {
		t.Warn("custom setup: %v", err)
		return
	}
	defer done()
	t0 := time.Now()
	var tail bytes.Buffer
	w := io.MultiWriter(log, &tail)
	if verbose {
		defer t.Pause()()
		w = io.MultiWriter(w, os.Stdout)
	}
	err = engine.BackendOf(m).Exec(ctx, t.Log(), m.Name, engine.ExecOptions{Command: []string{"sh", "-c", script}, Stdout: w, Stderr: w})
	if err != nil {
		recordCustomState(p, hash, "failed")
		t.Warn("the run_user of the custom setup failed: %v%s\n(vmchamp logs --custom has all of it; it runs again at the next start)", err, indentTail(tail.String(), 5))
		return
	}
	recordCustomState(p, hash, "done")
	ui.Sub(t.Log(), "ran the run_user of the custom setup in %s", ui.Dur(time.Since(t0)))
}

// removeCustomImages removes p's custom layer images (a container's) of
// the engine, if it answers: they are of no other project.
// Without the engine lock (engine.Open): they are p's alone (their
// prekey holds p's key), and the caller holds p's machine lock, so no
// start of p builds or uses them meanwhile.
func removeCustomImages(ctx context.Context, t *ui.Task, p *project.Project) {
	cli, err := engine.Open(ctx)
	if err != nil {
		ui.Sub(t.Log(), "the layer images of the custom setup stay: %v", err)
		return
	}
	engine.RemoveTags(ctx, cli, plan.LayerRepo, "", []string{plan.CustomOwnerLabel + "=" + p.Key(), engine.SetupFilter()}, t.Log())
}

// indentTail is the last n lines of s, indented, after a newline; ""
// if s is empty.
func indentTail(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	ls := strings.Split(s, "\n")
	ls = ls[max(0, len(ls)-n):]
	return "\n  " + strings.Join(ls, "\n  ")
}

// recordCustomState records how p's run_user of hash went at this start
// (status shows it). Failing to is no error.
func recordCustomState(p *project.Project, hash, how string) {
	path, err := p.CustomStateFile()
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte(hash+" "+how+"\n"), 0o644)
}

// customState is how p's custom setup stands, for status: "none"
// (nothing in it), else what each function is and how run_user went.
func customState(p *project.Project) string {
	_, sc, err := projectCustom(p)
	if err != nil {
		return "broken: vmchamp setup edits it"
	}
	lh, uh := custom.Hash(sc.LayerBody), custom.Hash(sc.UserBody)
	if lh == "" && uh == "" {
		return "empty"
	}
	var parts []string
	if lh != "" {
		parts = append(parts, "run_layer")
	}
	if uh != "" {
		how := "not run yet"
		if path, err := p.CustomStateFile(); err == nil {
			if b, err := os.ReadFile(path); err == nil {
				if h, st, ok := strings.Cut(strings.TrimSpace(string(b)), " "); ok && h == uh {
					how = st
				}
			}
		}
		parts = append(parts, "run_user "+how)
	}
	return strings.Join(parts, " · ")
}
