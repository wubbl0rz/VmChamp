package main

// vmchamp features test: install a feature as a layer (plan.LayerScript)
// on each requested Linux and backend in parallel. The layers use their
// own prekey, so no project's cache is touched, and are removed after.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// testParallel bounds concurrent installs: each needs its own build
// container or VM, maybe a base build too.
const testParallel = 3

func allDistros() []*plan.Distro { return slices.Concat(plan.Distros, plan.MoreDistros) }

func distroFamily(n string) string { return guest.FamilyOf(n) }

// defaultTestDistros are the default of each family (rhel: the newest AlmaLinux).
func defaultTestDistros() []string {
	return []string{plan.Debian.Name, plan.Ubuntu.Name, plan.Fedora.Name, plan.Alma10.Name, plan.Arch.Name}
}

// testDistros parses --distro: names, a family (its default), or all.
func testDistros(v string) ([]*plan.Distro, error) {
	if v == "" {
		v = strings.Join(defaultTestDistros(), ",")
	}
	if v == "all" {
		return allDistros(), nil
	}
	var ds []*plan.Distro
	for n := range strings.SplitSeq(v, ",") {
		n = strings.TrimSpace(n)
		if n == "rhel" {
			n = plan.Alma10.Name
		}
		d := plan.DistroByName(n)
		if d == nil {
			var names []string
			for _, d := range allDistros() {
				names = append(names, d.Name)
			}
			return nil, fmt.Errorf("no Linux %q: one of %s, or all", n, strings.Join(names, " "))
		}
		if !slices.Contains(ds, d) {
			ds = append(ds, d)
		}
	}
	return ds, nil
}

// testBackends are the backends to test; container (docker) by default.
func testBackends(o featuresOpts, h settings.Host) ([]string, error) {
	var bs []string
	if *o.all || *o.container || !*o.vm {
		if !h.Engine {
			if !*o.all {
				return nil, fmt.Errorf("no container engine here (docker or podman): try --vm")
			}
		} else {
			bs = append(bs, engine.BackendContainer)
		}
	}
	if *o.all || *o.vm {
		if !h.VMs {
			if !*o.all {
				return nil, fmt.Errorf("no VMs here: %s", h.NoVMs)
			}
		} else {
			bs = append(bs, engine.BackendVM)
		}
	}
	if len(bs) == 0 {
		return nil, fmt.Errorf("neither a container engine nor VMs here")
	}
	return bs, nil
}

func backendText(b string) string { return engine.CapsOf(b).Noun }

type testJob struct {
	d       *plan.Distro
	backend string
	result  string // ok, failed, skipped
	why     string // the reason, the output's last lines
	took    time.Duration
}

// lineWriter serializes writes so the jobs' phase lines don't interleave.
type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lineWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// testFeature installs name on the Linuxes and backends of o and prints a
// table of the results.
func testFeature(ctx context.Context, name string, o featuresOpts) error {
	b, err := guest.Builtin()
	if err != nil {
		return err
	}
	dir, err := project.FeaturesDir()
	if err != nil {
		return err
	}
	u, uerr := guest.LoadUserFeatures(dir, b)
	cat := guest.CatalogWith(b, u)
	f, ok := cat[name]
	if !ok {
		if uerr != nil {
			return fmt.Errorf("no feature %s\n%v", name, uerr)
		}
		return fmt.Errorf("no feature %s: vmchamp features lists them", name)
	}
	fs, err := newFeatureSet(cat, []string{name})
	if err != nil {
		return err
	}
	ds, err := testDistros(*o.distro)
	if err != nil {
		return err
	}
	h := settings.DetectHost()
	backends, err := testBackends(o, h)
	if err != nil {
		return err
	}
	logs, err := testLogDir(name)
	if err != nil {
		return err
	}
	fams := f.Families()
	var jobs []*testJob
	for _, be := range backends {
		for _, d := range ds {
			j := &testJob{d: d, backend: be}
			switch {
			case !d.Supported():
				j.result, j.why = "skipped", "not on this architecture"
			case !slices.Contains(fams, distroFamily(d.Name)):
				j.result, j.why = "skipped", "no entry for "+distroFamily(d.Name)
			case f.Requires.Possible(settings.MachineOf(be, d.Name), guest.CatalogLookup(cat)) != "":
				j.result, j.why = "skipped", "not here: "+f.Requires.Possible(settings.MachineOf(be, d.Name), guest.CatalogLookup(cat))
			}
			jobs = append(jobs, j)
		}
	}
	run := 0
	for _, j := range jobs {
		if j.result == "" {
			run++
		}
	}
	fmt.Printf("Installing %s in %d throwaway %s (%s), %d at a time. Each takes as long as its packages;\n"+
		"a Linux whose base is not built yet takes minutes more (the base stays, for your projects).\n",
		name, run, plural(run, "layer"), strings.Join(backendsText(backends), " and "), min(run, testParallel))
	started := time.Now()
	out := &lineWriter{w: os.Stdout}
	sem := make(chan struct{}, testParallel)
	var wg sync.WaitGroup
	nonce := make([]byte, 4)
	rand.Read(nonce)
	for _, j := range jobs {
		if j.result != "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				j.result, j.why = "failed", "interrupted"
				return
			}
			defer func() { <-sem }()
			t0 := time.Now()
			err := runTestJob(ctx, j, fs, hex.EncodeToString(nonce), h, logs, out)
			j.took = time.Since(t0)
			if err != nil {
				j.result, j.why = "failed", err.Error()
			} else {
				j.result = "ok"
			}
			fmt.Fprintf(out, "%s %s: %s in %s\n", j.d.Name, backendText(j.backend), j.result, ui.Dur(j.took))
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	failed := printTestTable(os.Stdout, jobs)
	fmt.Printf("%s in %s; the output of each: %s\n", name, ui.Dur(time.Since(started)), tildeHome(logs, homeDir()))
	if failed > 0 {
		return fmt.Errorf("%s failed on %d of %d", name, failed, run)
	}
	return nil
}

func backendsText(bs []string) []string {
	var t []string
	for _, b := range bs {
		t = append(t, backendText(b))
	}
	return t
}

// testLogDir is <cache>/vmchamp/features-test/<name>, the last run's logs.
func testLogDir(name string) (string, error) {
	cache, err := project.CacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "features-test", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0o755)
}

// printTestTable prints the results with each failure's last lines and
// returns how many failed.
func printTestTable(w io.Writer, jobs []*testJob) (failed int) {
	dw := len("linux")
	for _, j := range jobs {
		dw = max(dw, len(j.d.Name))
	}
	fmt.Fprintf(w, "\n%s\n", ui.Dim("  "+pad("linux", dw)+"  "+pad("backend", 9)+"  result"))
	for _, j := range jobs {
		res := j.result
		switch j.result {
		case "ok":
			res = "ok (" + ui.Dur(j.took) + ")"
		case "skipped":
			res = ui.Dim("skipped: " + j.why)
		case "failed":
			failed++
			res = ui.Bold("failed")
			if j.took > 0 {
				res += " (" + ui.Dur(j.took) + ")"
			}
		}
		fmt.Fprintf(w, "  %s  %s  %s\n", pad(j.d.Name, dw), pad(backendText(j.backend), 9), res)
		if j.result == "failed" {
			for l := range strings.Lines(lastLines(j.why, 6)) {
				fmt.Fprintf(w, "      %s", ui.Dim(ui.Safe(strings.TrimRight(l, "\n")))+"\n")
			}
		}
	}
	return failed
}

func lastLines(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(ls[max(len(ls)-n, 0):], "\n") + "\n"
}

// runTestJob builds a layer of fs on j's base (building the base if
// missing) under this run's prekey (nonce), then removes it. Output goes
// to logs/<linux>-<backend>.log.
func runTestJob(ctx context.Context, j *testJob, fs plan.FeatureSet, nonce string, h settings.Host, logs string, out io.Writer) error {
	s := settings.Defaults(h)
	s.Distro, s.Backend, s.Network = j.d.Name, j.backend, engine.DefaultNetwork(j.backend)
	label := j.d.Name + "-" + backendText(j.backend)
	logPath := filepath.Join(logs, label+".log")
	log, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	var tail bytes.Buffer
	lw := io.MultiWriter(log, &tail)
	// A machine-less project; its base is the user's of that Linux (plan.BaseUser).
	p := project.Scratch("ftest-" + label)
	if bl, err := p.BuildLogFile(); err == nil {
		defer func() {
			if _, err := os.Stat(bl); err == nil {
				os.Rename(bl, filepath.Join(logs, label+".base.log"))
			}
		}()
	}
	task := ui.NewLineTask(j.d.Name+" "+backendText(j.backend), time.Now(), out, lw)
	closeEngine := func() {}
	defer func() { closeEngine() }()
	var ec *engineConn
	var baseUnlock func()
	lockBase := func() error {
		if baseUnlock != nil {
			return nil
		}
		u, err := engine.LockBase(ctx, task.Log(), baseOwner(p, &s), s.Linux().Name)
		if err != nil {
			return err
		}
		baseUnlock = u
		prev := closeEngine
		closeEngine = func() { prev(); u() }
		return nil
	}
	engineCli := func() (*engineConn, error) {
		if ec == nil {
			if err := lockBase(); err != nil {
				return nil, err
			}
			c, done, err := connectFor(ctx, task, s.Backend)
			if err != nil {
				return nil, err
			}
			ec = c
			prev := closeEngine
			closeEngine = func() { done(); prev() }
		}
		return ec, nil
	}
	task.Phase("looking for the base")
	src, err := findBase(ctx, task, lockBase, engineCli, p, &s, baseRef(p, &s))
	if err != nil {
		return fmt.Errorf("the base: %w", err)
	}
	prekey := plan.Hash("features test " + nonce + "\n" + plan.LayerPrekey(src.base.ID, fs))
	script := plan.LayerScript(p.User, layerKind(&s), fs)
	// The output's last lines (without the build's "--> ") and the error's
	// first line; the log has everything.
	failed := func(err error) error {
		var ls []string
		for l := range strings.Lines(tail.String()) {
			if !strings.HasPrefix(l, "--> ") {
				ls = append(ls, l)
			}
		}
		first, _, _ := strings.Cut(err.Error(), "\n")
		return fmt.Errorf("%s%s", lastLines(strings.Join(ls, ""), 5), first)
	}
	task.Phase("installing %s", fs[0].Name)
	if engine.CapsOf(j.backend).Artifact == engine.ArtifactDisk {
		// The engine was only needed for the base: release it (a builder VM).
		closeEngine()
		closeEngine = func() {}
		l, err := engine.BuildVMLayer(ctx, engine.VMLayerOptions{
			Base: src.disk, BaseName: filepath.Base(src.disk.Dir), Prekey: prekey, Features: fs.Names(),
			User: p.User, Script: script, CPUs: s.CPUs, MemMiB: s.MemMiB, Log: lw,
		})
		if err != nil {
			return failed(err)
		}
		if err := os.RemoveAll(l.Files.Dir); err != nil {
			ui.Sub(lw, "removing %s: %v", l.Files.Dir, err)
		}
		return nil
	}
	c, err := engineCli()
	if err != nil {
		return err
	}
	ref, err := engine.BuildLayerImage(ctx, c.cli, engine.LayerImageOptions{
		Base: src.image, BaseID: src.base.ID, Prekey: prekey, Script: script,
		// The table shows the step and a failure's lines.
		Context: os.TempDir(), Log: lw, LogPath: tildeHome(logPath, homeDir()), Out: io.Discard,
	})
	if err != nil {
		return failed(err)
	}
	if err := engine.RemoveImage(context.WithoutCancel(ctx), c.cli, ref); err != nil {
		ui.Sub(lw, "removing %s: %v", ref, err)
	}
	return nil
}
