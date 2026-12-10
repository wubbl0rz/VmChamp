package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// followingMachines runs followMachines on groups until stop.
func followingMachines(t *testing.T, groups []logGroup) (out, errOut *syncBuilder, done <-chan error, stop func() error) {
	t.Helper()
	poll, mpoll := logsPoll, logsMachinePoll
	logsPoll, logsMachinePoll = 5*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { logsPoll, logsMachinePoll = poll, mpoll })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out, errOut = &syncBuilder{}, &syncBuilder{}
	ch := make(chan error)
	var err error
	go func() { err = followMachines(ctx, out, errOut, groups); close(ch) }()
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
		{prefix: cw, files: []logFile{{name: "console", path: web}}, there: mw.there},
		{prefix: ca, files: []logFile{{name: "console", path: api}}, there: ma.there},
	})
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

// Logs without a machine (the builder's) do not keep followMachines going
// once every machine is removed; alone, they go on until stopped.
func TestFollowMachinesBuilderOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "builder")
	writeLog(t, path, "b\n")
	out, _, done, stop := followingMachines(t, []logGroup{{prefix: "    ", files: []logFile{{name: "builder", path: path, builder: true}}}})
	waitFor(t, out, "    "+logLabel("builder")+"b\n")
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

// The groups of several machines: each its own name column, as wide as
// the longest name; the builder's logs once, with an empty column and no
// machine to end with.
func TestFollowGroups(t *testing.T) {
	a, b := twoProjects(t)
	ctx := context.Background()
	ts, err := logsTargets(ctx, []string{a.Dir, b.Dir, a.Dir}, false, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].p.Dir != a.Dir || ts[1].p.Dir != b.Dir {
		t.Fatalf("targets %+v: want a, b once each", ts)
	}
	gs, err := followGroups(ts)
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 3 {
		t.Fatalf("%d groups, want a, b and the builder's", len(gs))
	}
	width := max(len(a.Name), len(b.Name))
	for i, p := range []*project.Project{a, b} {
		g := gs[i]
		if g.prefix != machineColumn(p.Name, i, width) || g.there == nil {
			t.Errorf("group %d: prefix %q, there %v", i, g.prefix, g.there != nil)
		}
		for _, f := range g.files {
			if f.builder {
				t.Errorf("group %d has the builder's %s", i, f.name)
			}
		}
	}
	shared := gs[2]
	if shared.prefix != strings.Repeat(" ", width+1) || shared.there != nil {
		t.Errorf("builder group: prefix %q, there %v", shared.prefix, shared.there != nil)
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

// --all: the machines logsAll lists, running ones with -f; none is a line,
// not an error.
func TestLogsAll(t *testing.T) {
	a, b := twoProjects(t)
	old := logsAll
	t.Cleanup(func() { logsAll = old })
	var asked []bool
	logsAll = func(_ context.Context, running bool) ([]string, error) {
		asked = append(asked, running)
		if running {
			return nil, nil
		}
		return []string{a.Dir, b.Dir}, nil
	}
	got := stdoutOf(t, func() error { return logs(context.Background(), []string{"--all"}) })
	if !strings.HasPrefix(got, a.Name+"  ") || !strings.Contains(got, "\n"+b.Name+"  ") {
		t.Errorf("logs --all:\n%s", got)
	}
	got = stdoutOf(t, func() error { return logs(context.Background(), []string{"--all", "-f"}) })
	if got != noMachines(true)+"\n" {
		t.Errorf("logs --all -f without a running machine: %q", got)
	}
	if len(asked) != 2 || asked[0] || !asked[1] {
		t.Errorf("logsAll asked for running %v, want false then true", asked)
	}

	// --all with a log asked for: each machine that has it.
	ts, err := logsTargets(context.Background(), nil, true, false, []logSource{logSources[2]})
	if err != nil || len(ts) != 2 {
		t.Errorf("--all --console of two vm projects: %d, %v", len(ts), err)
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

// The errors of the command line: --path, --raw with several machines,
// --all with -m, and a second -m to a command that takes one machine.
func TestLogsSeveralErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"logs", "--path", "-m", "a", "-m", "b"}, "error: --path takes one machine"},
		{[]string{"logs", "--path", "--all"}, "error: --path takes one machine"},
		{[]string{"logs", "--console", "--raw", "-m", "a", "-m", "b"}, "error: --raw takes one machine"},
		{[]string{"logs", "--all", "-m", "a"}, "error: --all and -m do not go together"},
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
