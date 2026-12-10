package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The name column: each machine in its palette colour, in their order,
// padded to the longest; with NO_COLOR (no colour) the bare name.
func TestMachineColumn(t *testing.T) {
	old := ui.SetColor(true)
	t.Cleanup(func() { ui.SetColor(old) })
	if got, want := machineColumn("web", 0, 5), "\033[36mweb  \033[0m "; got != want {
		t.Errorf("machineColumn(web, 0) = %q, want %q", got, want)
	}
	if got := machineColumn("api", 1, 5); !strings.HasPrefix(got, "\033[35m") {
		t.Errorf("machineColumn(api, 1) = %q, want magenta", got)
	}
	if machineColor(len(machinePalette)) != machineColor(0) {
		t.Error("the palette does not wrap")
	}
	for _, c := range machinePalette {
		// Not the network modes' green and gold.
		for _, mode := range []string{"internet", "filtered"} {
			for _, light := range []bool{false, true} {
				if c == "32" || c == "38;5;"+ui.ModeColor(mode, light) {
					t.Errorf("palette colour %s is network mode %s's", c, mode)
				}
			}
		}
	}
	ui.SetColor(false)
	if got := machineColumn("web", 0, 5); got != "web   " {
		t.Errorf("without colour: %q", got)
	}
}

// followingMachines runs followMachines on groups (with name columns)
// until stop.
func followingMachines(t *testing.T, groups []logGroup, more moreMachines) (out, errOut *syncBuilder, done <-chan error, stop func() error) {
	t.Helper()
	poll, mpoll := logsPoll, logsMachinePoll
	logsPoll, logsMachinePoll = 5*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { logsPoll, logsMachinePoll = poll, mpoll })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out, errOut = &syncBuilder{}, &syncBuilder{}
	ch := make(chan error)
	var err error
	go func() { err = followMachines(ctx, out, errOut, groups, true, more); close(ch) }()
	return out, errOut, ch, func() error { cancel(); <-ch; return err }
}

// -f of several machines interleaves their lines as they come, each after
// the machine's column and the log's label; one machine removed ends its
// logs only, the last one followMachines.
func TestFollowMachines(t *testing.T) {
	dir := t.TempDir()
	web, api := filepath.Join(dir, "web"), filepath.Join(dir, "api")
	writeLog(t, web, "web 1\n")
	writeLog(t, api, "")
	mw, ma := &fakeMachine{here: true}, &fakeMachine{here: true}
	cw, ca := machineColumn("web", 0, 3), machineColumn("api", 1, 3)
	lc := logLabel("console")
	out, errOut, done, stop := followingMachines(t, []logGroup{
		{name: "web", files: []logFile{{name: "console", path: web}}, there: mw.there},
		{name: "api", files: []logFile{{name: "console", path: api}}, there: ma.there},
	}, nil)
	want := cw + lc + "web 1\n"
	waitFor(t, out, want)
	appendLog(t, api, "api 1\n")
	want += ca + lc + "api 1\n"
	waitFor(t, out, want)
	appendLog(t, web, "web 2\n")
	want += cw + lc + "web 2\n"
	waitFor(t, out, want)

	// web removed: its last line, then on with api.
	appendLog(t, web, "web bye\n")
	mw.set(false, nil)
	waitFor(t, errOut, cw+ui.Dim("machine removed")+"\n")
	want += cw + lc + "web bye\n"
	waitFor(t, out, want)
	running(t, done)
	appendLog(t, web, "web again\n") // no longer followed
	appendLog(t, api, "api 2\n")
	want += ca + lc + "api 2\n"
	waitFor(t, out, want)

	ma.set(false, nil)
	ended(t, done, stop)
	if got := errOut.String(); !strings.HasSuffix(got, ca+ui.Dim(removed)+"\n") {
		t.Errorf("stderr %q", got)
	}
}

// --all -f: without a machine it waits for one; a machine that comes is
// followed, in the next colour, the name column wider from then on for a
// longer name; with all removed it goes on.
func TestFollowMachinesMore(t *testing.T) {
	dir := t.TempDir()
	web, backend := filepath.Join(dir, "web"), filepath.Join(dir, "backend")
	writeLog(t, web, "web 1\n")
	writeLog(t, backend, "backend 1\n")
	mw, mb := &fakeMachine{here: true}, &fakeMachine{here: true}
	var mu sync.Mutex
	var come []logGroup
	more := func(context.Context, []string) []logGroup {
		mu.Lock()
		defer mu.Unlock()
		gs := come
		come = nil
		return gs
	}
	arrive := func(g logGroup) {
		mu.Lock()
		come = append(come, g)
		mu.Unlock()
	}
	lc := logLabel("console")
	out, errOut, done, stop := followingMachines(t, nil, more)
	waiting := ui.Dim("no machines yet, waiting for one") + "\n"
	waitFor(t, errOut, waiting)

	arrive(logGroup{name: "web", files: []logFile{{name: "console", path: web}}, there: mw.there})
	cw := machineColumn("web", 0, 3)
	want := cw + lc + "web 1\n"
	waitFor(t, out, want)

	arrive(logGroup{name: "backend", files: []logFile{{name: "console", path: backend}}, there: mb.there})
	cb, cw7 := machineColumn("backend", 1, 7), machineColumn("web", 0, 7)
	want += cb + lc + "backend 1\n"
	waitFor(t, out, want)
	appendLog(t, web, "web 2\n")
	want += cw7 + lc + "web 2\n" // wider from now on
	waitFor(t, out, want)

	mw.set(false, nil)
	waitFor(t, errOut, waiting+cw+ui.Dim("machine added")+"\n"+cb+ui.Dim("machine added")+"\n"+
		cw7+ui.Dim("machine removed")+"\n")
	mb.set(false, nil)
	waitFor(t, errOut, waiting+cw+ui.Dim("machine added")+"\n"+cb+ui.Dim("machine added")+"\n"+
		cw7+ui.Dim("machine removed")+"\n"+cb+ui.Dim("machine removed")+"\n")
	time.Sleep(30 * time.Millisecond)
	running(t, done)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Logs without a machine (the builder's) go on until stopped.
func TestFollowMachinesBuilderOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "builder")
	writeLog(t, path, "b\n")
	out, _, done, stop := followingMachines(t, []logGroup{{files: []logFile{{name: "builder", path: path, builder: true}}}}, nil)
	waitFor(t, out, " "+logLabel("builder")+"b\n")
	time.Sleep(30 * time.Millisecond)
	running(t, done)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// twoProjects are two projects of the backend vm without machines (logsMachine
// stubbed), in one isolated home.
func twoProjects(t *testing.T) (a, b *project.Project) {
	t.Helper()
	isolatedProject(t)
	root := t.TempDir()
	for _, n := range []string{"web", "api"} {
		if err := os.Mkdir(filepath.Join(root, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a, b = project.At(filepath.Join(root, "web")), project.At(filepath.Join(root, "api"))
	old := logsMachine
	t.Cleanup(func() { logsMachine = old })
	logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) { return nil, nil }
	return a, b
}

// The groups of several machines: each under its name; the builder's
// logs once, without a name or a machine to end with.
func TestFollowGroups(t *testing.T) {
	a, b := twoProjects(t)
	ctx := context.Background()
	ts, err := logsTargets(ctx, []string{a.Dir, b.Dir, a.Dir}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].p.Dir != a.Dir || ts[1].p.Dir != b.Dir {
		t.Fatalf("targets %+v: want a, b once each", ts)
	}
	gs, err := followGroups(ts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 3 {
		t.Fatalf("%d groups, want a, b and the builder's", len(gs))
	}
	for i, p := range []*project.Project{a, b} {
		g := gs[i]
		if g.name != p.Name || g.there == nil {
			t.Errorf("group %d: name %q, there %v", i, g.name, g.there != nil)
		}
		for _, f := range g.files {
			if f.builder {
				t.Errorf("group %d has the builder's %s", i, f.name)
			}
		}
	}
	shared := gs[2]
	if shared.name != "" || shared.there != nil {
		t.Errorf("builder group: name %q, there %v", shared.name, shared.there != nil)
	}
	var names []string
	for _, f := range shared.files {
		names = append(names, f.name)
	}
	if got := strings.Join(names, " "); got != "builder builder-net bootstrap bootstrap-net" {
		t.Errorf("builder group: %s", got)
	}
}

// Without -f, several machines come one after another, each under its
// heading.
func TestLogsSeveralOverview(t *testing.T) {
	a, b := twoProjects(t)
	writeLog(t, mustPath(t, a.BuildLogFile), "built a\n")
	writeLog(t, mustPath(t, b.BuildLogFile), "built b\n")
	got := stdoutOf(t, func() error { return logs(context.Background(), []string{"-m", a.Dir, "--machine", b.Dir}) })
	ia, ib := strings.Index(got, a.Name+"  "+a.Dir+"\n"), strings.Index(got, "\n\n"+b.Name+"  "+b.Dir+"\n")
	if ia != 0 || ib < 0 {
		t.Fatalf("headings missing or out of order:\n%s", got)
	}
	if !strings.Contains(got[:ib], "  built a\n") || !strings.Contains(got[ib:], "  built b\n") {
		t.Errorf("each machine's logs under its heading:\n%s", got)
	}

	// A log asked for: in full, each machine under its heading.
	got = stdoutOf(t, func() error { return logs(context.Background(), []string{"--build", "-m", a.Dir, "-m", b.Dir}) })
	want := a.Name + "  " + a.Dir + "\nbuild  " + mustPath(t, a.BuildLogFile) + "\nbuilt a\n\n" +
		b.Name + "  " + b.Dir + "\nbuild  " + mustPath(t, b.BuildLogFile) + "\nbuilt b\n"
	if got != want {
		t.Errorf("logs --build of two:\n%s\nwant:\n%s", got, want)
	}
}

// --path of several machines: each path once, the builder's too.
func TestLogsSeveralPaths(t *testing.T) {
	a, b := twoProjects(t)
	got := stdoutOf(t, func() error {
		return logs(context.Background(), []string{"--path", "--build", "--builder", "-m", a.Dir, "-m", b.Dir})
	})
	builder, _ := engine.BuilderConsoleLog()
	builderNet, _ := engine.BuilderNetLog()
	want := strings.Join([]string{mustPath(t, a.BuildLogFile), builder, builderNet, mustPath(t, b.BuildLogFile)}, "\n") + "\n"
	if got != want {
		t.Errorf("logs --path of two:\n%s\nwant:\n%s", got, want)
	}
}

// --builder shows the builder's network helper too, --bootstrap its own:
// there are no options of their own for them.
func TestBuilderOptionHelper(t *testing.T) {
	fl, _ := logsFlags()
	for _, o := range []string{"builder-net", "bootstrap-net"} {
		if fl.Lookup(o) != nil {
			t.Errorf("logs has --%s", o)
		}
	}
	p := isolatedProject(t)
	old := logsMachine
	t.Cleanup(func() { logsMachine = old })
	logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) { return nil, nil }
	got := stdoutOf(t, func() error { return logs(context.Background(), []string{"--path", "--bootstrap", "-m", p.Dir}) })
	boot, _ := engine.BootstrapLog()
	bootNet, _ := engine.BootstrapNetLog()
	if got != boot+"\n"+bootNet+"\n" {
		t.Errorf("logs --path --bootstrap: %q", got)
	}
	if got := logsCommand(p, "builder-net"); !strings.Contains(got, "vmchamp logs --builder") || strings.Contains(got, "--builder-net") {
		t.Errorf("the command of builder-net: %q", got)
	}
}

// --all: every machine logsAll lists; none is a line, not an error.
func TestLogsAll(t *testing.T) {
	a, b := twoProjects(t)
	old := logsAll
	t.Cleanup(func() { logsAll = old })
	names := []string{a.Dir, b.Dir}
	logsAll = func(context.Context, machineLister) ([]string, error) { return names, nil }
	got := stdoutOf(t, func() error { return logs(context.Background(), []string{"--all"}) })
	if !strings.HasPrefix(got, a.Name+"  ") || !strings.Contains(got, "\n"+b.Name+"  ") {
		t.Errorf("logs --all:\n%s", got)
	}

	// moreOf: those not followed yet, without the builder's logs.
	more := moreOf(nil, installedMachines)
	gs := more(context.Background(), []string{a.Name})
	if len(gs) != 1 || gs[0].name != b.Name {
		t.Errorf("more with %s followed: %+v", a.Name, gs)
	}
	for _, g := range gs {
		for _, f := range g.files {
			if f.builder {
				t.Errorf("more brings the builder's %s", f.name)
			}
		}
	}

	names = nil
	got = stdoutOf(t, func() error { return logs(context.Background(), []string{"--all"}) })
	if got != noMachines()+"\n" {
		t.Errorf("logs --all without a machine: %q", got)
	}
}

func mustPath(t *testing.T, f func() (string, error)) string {
	t.Helper()
	path, err := f()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// The errors of the command line: --raw with several machines, --all with
// -m, and a second -m to a command that takes one machine.
func TestLogsSeveralErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"logs", "--console", "--raw", "-m", "a", "-m", "b"}, "error: --raw takes one machine"},
		{[]string{"logs", "--console", "--raw", "--all"}, "error: --raw takes one machine"},
		{[]string{"logs", "--all", "-m", "a"}, "error: --all and -m do not go together"},
		{[]string{"logs", "--builder-net"}, "error: unknown option --builder-net"},
		{[]string{"start", "-m", "aa", "-m", "bb"}, "error: -m given twice: start takes one machine\n"},
		{[]string{"status", "-m", "aa", "--machine", "bb"}, "error: -m given twice: status takes one machine\n"},
		{[]string{"filter", "--machine", "aa", "-m", "bb"}, "error: -m given twice: filter takes one machine\n"},
		{[]string{"setup", "-m", "aa", "-m", "aa"}, "error: -m given twice: setup takes one machine\n"},
	} {
		_, stderr, code := runMain(t, c.args...)
		if code != 2 || !strings.HasPrefix(stderr, c.want) {
			t.Errorf("%q: exit %d, stderr %q, want %q", c.args, code, stderr, c.want)
		}
	}
}
