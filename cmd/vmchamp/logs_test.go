package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func writeLog(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tailLines keeps the last n lines that are not empty, "\r" ending a line
// too, and tells whether there were more.
func TestTailLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	var b strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	b.WriteString("\n10%\r100%\r\n  indented\n")
	writeLog(t, path, b.String())
	lines, more, err := tailLines(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"line 28", "line 29", "10%", "100%", "  indented"}
	if !slices.Equal(lines, want) || !more {
		t.Errorf("got %q more=%v, want %q more=true", lines, more, want)
	}
	lines, more, _ = tailLines(path, 100)
	if len(lines) != 33 || more {
		t.Errorf("all: %d lines more=%v, want 33 and false", len(lines), more)
	}
}

// A long log: only its end is read, the cut first line left out.
func TestTailLinesLong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	writeLog(t, path, strings.Repeat("x", 300<<10)+"\nlast\n")
	lines, more, err := tailLines(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lines, []string{"last"}) || !more {
		t.Errorf("got %q more=%v", lines, more)
	}
}

// plainWriter drops escape sequences and control characters, keeps
// indentation and tabs, ends lines at "\r" too and takes a "\r\n" as one,
// also a "\r\r\n" (a container's tty makes systemd's "\r\n" one).
func TestPlainWriter(t *testing.T) {
	var out strings.Builder
	w := &plainWriter{w: &out}
	in := "\x1b[31mred\x1b[0m\r\n  \tindented\n\x1b]0;title\x07bell\x07\n50%\r100%\rok\r\r\n\nrest"
	// In pieces, split inside the sequences too.
	for _, part := range strings.SplitAfter(in, "\x1b") {
		w.Write([]byte(part))
	}
	w.Flush()
	want := "red\n  \tindented\nbell\n50%\n100%\nok\n\nrest\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}

	// A line without end is written in pieces, not kept as it grows.
	out.Reset()
	for range 10000 {
		w.Write([]byte(strings.Repeat("y", 1000)))
	}
	if len(w.buf) > lineMax || out.Len() < 9000*1000 {
		t.Errorf("kept %d bytes, wrote %d", len(w.buf), out.Len())
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"  keep  ":           "  keep",
		"a\x1b[2Jb":          "ab",
		"a\x00b\tc":          "a b\tc",
		"\x1b[1;31m!\x1b[0m": "!",
	} {
		if got := ui.Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}

// The overview: each log with its heading, "none yet" for one not there,
// the hint for a longer one.
func TestLogsOverview(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	build, _ := p.BuildLogFile()
	var b strings.Builder
	for i := range logsTail + 3 {
		fmt.Fprintf(&b, "step %d\n", i)
	}
	writeLog(t, build, b.String())
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, sourcesOf(engine.BackendContainer, logSources)); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"build  just now  " + build,
		"vmchamp logs --build toy",
		"  step 3\n",
		"  step 22\n",
		"bridge  none yet",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("overview has no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "step 2\n") {
		t.Errorf("overview shows more than %d lines:\n%s", logsTail, got)
	}

	// A long line (a RUN of base64) is cut, saying how much more it has.
	long := "#5 RUN echo " + strings.Repeat("QUJD", 2600)
	writeLog(t, build, "before\n"+long+"\nafter\n")
	out.Reset()
	if err := logsOverview(context.Background(), &out, p, sourcesOf(engine.BackendContainer, logSources)); err != nil {
		t.Fatal(err)
	}
	got = out.String()
	want := "  " + long[:logsLineMax] + " … " + ui.Bytes(int64(len(long)-logsLineMax)) + " more\n"
	if !strings.Contains(got, want) || !strings.Contains(got, "  after\n") || len(got) > 2000 {
		t.Errorf("long line not cut:\n%s", got)
	}
}

// shortLine counts characters, not bytes, and leaves short lines alone.
func TestShortLine(t *testing.T) {
	if got := shortLine("äöü", 3); got != "äöü" {
		t.Errorf("at the limit: %q", got)
	}
	if got := shortLine("äöüx", 3); got != "äöü … 1 B more" {
		t.Errorf("past it: %q", got)
	}
}

// The console is a file on vm, the container's output on docker: listed
// on both; in the overview of a vm machine its log is shown.
func TestConsoleSource(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	names := func(ss []logSource) (n []string) {
		for _, s := range ss {
			n = append(n, s.name)
		}
		return n
	}
	if got := strings.Join(names(sourcesOf(engine.BackendContainer, logSources)), " "); got != "build bridge console" {
		t.Errorf("docker: %s", got)
	}
	if got := strings.Join(names(sourcesOf(engine.BackendVM, logSources)), " "); got != "build bridge console builder builder-net bootstrap bootstrap-net" {
		t.Errorf("vm: %s", got)
	}
	console := sourceNamed(t, "console")
	if err := checkSources(p, engine.BackendContainer, []logSource{logSources[0], console}); err != nil {
		t.Errorf("docker --console: %v", err)
	}
	if err := checkSources(p, "nobackend", []logSource{console}); err == nil ||
		err.Error() != "toy is on the backend nobackend: only machines of the backend vm or container have a console log" {
		t.Errorf("--console of a backend without: %v", err)
	}
	if err := checkSources(p, engine.BackendVM, []logSource{console}); err != nil {
		t.Errorf("vm --console: %v", err)
	}
	path, _ := consoleFile(engine.BackendVM)(p)
	if want := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "vmchamp", "vm", "machines", p.VM(), "console.log"); path != want {
		t.Errorf("console at %s, want %s", path, want)
	}
	writeLog(t, path, "[    0.000000] Linux version 6.12\nWelcome to Debian\n")
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, sourcesOf(engine.BackendVM, logSources)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "console  just now  "+path) || !strings.Contains(out.String(), "  Welcome to Debian\n") {
		t.Errorf("overview:\n%s", out.String())
	}
}

// sourceNamed is the log source called name.
func sourceNamed(t *testing.T, name string) logSource {
	t.Helper()
	i := slices.IndexFunc(logSources, func(s logSource) bool { return s.name == name })
	if i < 0 {
		t.Fatalf("no log source %s", name)
	}
	return logSources[i]
}

// The builder's logs (its console and netd, the bootstrap's console and
// netd) are one for all projects, each a file of its own in the
// builder's dir: listed for a vm or a project without a backend yet, not
// for a container; asked for, of any; their hint and command name no
// project; a missing one says why.
func TestBuilderSources(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "vmchamp", "vm", "builder")
	for _, c := range []struct {
		name, file string
		rotates    bool
		none       string
	}{
		{"builder", "console.log", true, "no builder log yet: the builder of the backend vm, the VM vmchamp-builder-vm, starts when vmchamp makes a vm's disk"},
		{"builder-net", "netd.log", false, "no builder-net log yet: the builder of the backend vm, the VM vmchamp-builder-vm, starts when vmchamp makes a vm's disk"},
		{"bootstrap", "bootstrap.log", false, "no bootstrap log yet: vmchamp bootstraps the builder of the backend vm at the first build of a vm's base, and again when its image is old"},
		{"bootstrap-net", "bootstrap-netd.log", false, "no bootstrap-net log yet: vmchamp bootstraps the builder of the backend vm at the first build of a vm's base, and again when its image is old"},
	} {
		s := sourceNamed(t, c.name)
		path, err := s.file(p)
		if want := filepath.Join(dir, c.file); err != nil || path != want {
			t.Errorf("%s at %s (%v), want %s", c.name, path, err, want)
		}
		if other, _ := s.file(project.Scratch("other")); other != path {
			t.Errorf("%s of another project: %s, want %s", c.name, other, path)
		}
		if !s.builder || s.rotates != c.rotates {
			t.Errorf("%s: builder %v, rotates %v", c.name, s.builder, s.rotates)
		}
		for backend, want := range map[string]bool{engine.BackendVM: true, "": true, engine.BackendContainer: false} {
			got := slices.ContainsFunc(sourcesOf(backend, logSources), func(h logSource) bool { return h.name == c.name })
			if got != want {
				t.Errorf("backend %q lists %s: %v, want %v", backend, c.name, got, want)
			}
		}
		if err := checkSources(p, engine.BackendContainer, []logSource{s}); err != nil {
			t.Errorf("container --%s: %v", c.name, err)
		}
		if got := askedOf(engine.BackendContainer, []logSource{sourceNamed(t, "build"), s}); len(got) != 2 || got[1].name != c.name {
			t.Errorf("container --build --%s: %v", c.name, got)
		}
		if !onlyBuilder([]logSource{s}) || onlyBuilder([]logSource{s, sourceNamed(t, "build")}) {
			t.Errorf("onlyBuilder %s", c.name)
		}
		if got := ui.Plain(logsCommand(project.At(t.TempDir()), c.name)); got != "vmchamp logs --"+c.name {
			t.Errorf("logsCommand: %q", got)
		}
		if err := pageLogs(context.Background(), p, []logSource{s}, false); err == nil || err.Error() != c.none {
			t.Errorf("no %s log: %v", c.name, err)
		}
	}
	if got := ui.Plain(logsCommand(project.At(t.TempDir()), "builder")); got != engine.BuilderLogCommand {
		t.Errorf("logsCommand builder: %q, want %q", got, engine.BuilderLogCommand)
	}
	if got := ui.Plain(logsCommand(project.At(t.TempDir()), "bootstrap")); got != engine.BootstrapLogCommand {
		t.Errorf("logsCommand bootstrap: %q, want %q", got, engine.BootstrapLogCommand)
	}
}

// The overview shows the bootstrap log's end with the command of the
// whole, and the builder's console with its rotated part (of the same
// boot) before.
func TestBuilderLogsOverview(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	path, _ := sourceNamed(t, "bootstrap").file(p)
	console, _ := sourceNamed(t, "builder").file(p)
	writeLog(t, bridge.Old(console), "Linux version 6.12\n")
	writeLog(t, console, "vmchamp-builder login:\n")

	var b strings.Builder
	for i := range logsTail + 3 {
		fmt.Fprintf(&b, "[bootstrap] step %d\n", i)
	}
	writeLog(t, path, b.String())
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, sourcesOf(engine.BackendVM, logSources)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "bootstrap  just now  "+path) || !strings.Contains(out.String(), "the whole log: vmchamp logs --bootstrap\n") ||
		!strings.Contains(out.String(), "  [bootstrap] step 22\n") ||
		!strings.Contains(out.String(), "builder  just now  "+console+"\n  Linux version 6.12\n  vmchamp-builder login:\n") ||
		!strings.Contains(out.String(), "builder-net  none yet\n") || !strings.Contains(out.String(), "bootstrap-net  none yet\n") {
		t.Errorf("overview:\n%s", out.String())
	}
}

// --builder, --builder-net and --bootstrap-net go like --bootstrap: of
// the project's backend, a container's too; the builder's console
// has its rotated part first.
func TestLogsBuilderOfContainer(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("backend = \""+engine.BackendContainer+"\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := logsMachine
	t.Cleanup(func() { logsMachine = old })
	logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) { return nil, nil }
	for _, name := range []string{"builder", "builder-net", "bootstrap-net"} {
		if err := logs(context.Background(), []string{"--" + name, p.Dir}); err == nil || !strings.HasPrefix(err.Error(), "no "+name+" log yet: ") {
			t.Errorf("logs --%s of a container: %v", name, err)
		}
	}
	console, _ := engine.BuilderConsoleLog()
	writeLog(t, console, "login:\n")
	writeLog(t, bridge.Old(console), "Linux\n")
	if got := logParts(console, sourceNamed(t, "builder").rotates); !slices.Equal(got, []string{bridge.Old(console), console}) {
		t.Errorf("builder parts: %v", got)
	}
}

// --bootstrap is the builder's log of whatever backend the project is on,
// a container's too.
func TestLogsBootstrapOfContainer(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("backend = \""+engine.BackendContainer+"\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := logsMachine
	t.Cleanup(func() { logsMachine = old })
	logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) { return nil, nil }
	if err := logs(context.Background(), []string{"--bootstrap", p.Dir}); err == nil || !strings.HasPrefix(err.Error(), "no bootstrap log yet: ") {
		t.Errorf("logs --bootstrap of a container: %v", err)
	}
}

// syncBuilder is a strings.Builder for a writer and a reader at once.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// following runs followLogs on files until stop is called, which
// returns its error. out and errOut are what it wrote so far.
func following(t *testing.T, files ...logFile) (out, errOut *syncBuilder, stop func() error) {
	out, errOut, _, stop = followingMachine(t, nil, files...)
	return out, errOut, stop
}

// followingMachine is following with there for followLogs; done gets
// its error when it returns of itself.
func followingMachine(t *testing.T, there func(context.Context) (bool, error), files ...logFile) (out, errOut *syncBuilder, done <-chan error, stop func() error) {
	t.Helper()
	poll, mpoll := logsPoll, logsMachinePoll
	logsPoll, logsMachinePoll = 5*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { logsPoll, logsMachinePoll = poll, mpoll })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out, errOut = &syncBuilder{}, &syncBuilder{}
	// ch is closed once followLogs returned, its error in err: both
	// ended and stop may wait for it.
	ch := make(chan error)
	var err error
	go func() { err = followLogs(ctx, out, errOut, files, there); close(ch) }()
	return out, errOut, ch, func() error { cancel(); <-ch; return err }
}

// fakeMachine stands for the machine for followLogs: there answers
// with what set set last and counts the questions.
type fakeMachine struct {
	mu    sync.Mutex
	here  bool
	err   error
	asked int
}

func (f *fakeMachine) there(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	return f.here, f.err
}

func (f *fakeMachine) set(here bool, err error) {
	f.mu.Lock()
	f.here, f.err = here, err
	f.mu.Unlock()
}

// settle waits until followLogs asked at least twice since: once
// after what set set, whatever the question that ran meanwhile.
func (f *fakeMachine) settle(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	n := f.asked
	f.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		asked := f.asked
		f.mu.Unlock()
		if asked >= n+2 {
			return
		}
	}
	t.Fatalf("followLogs asked no more whether the machine is there")
}

// ended waits for followLogs to return of itself; stop then returns
// its error.
func ended(t *testing.T, done <-chan error, stop func() error) {
	t.Helper()
	select {
	case <-done:
		if err := stop(); err != nil {
			t.Errorf("followLogs: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("followLogs did not stop")
	}
}

// running tells that followLogs has not returned.
func running(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("followLogs stopped")
	default:
	}
}

const removed = "machine removed, stopping"

// A machine there at the start that is removed: followLogs writes what
// the log holds up to then, says so and stops; that it could not ask
// is no removal.
func TestFollowLogsMachineRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	writeLog(t, path, "one\n")
	m := &fakeMachine{here: true}
	l := logLabel("console")
	out, errOut, done, stop := followingMachine(t, m.there, logFile{name: "console", path: path, rotates: false})
	defer stop()
	waitFor(t, out, l+"one\n")
	m.set(false, fmt.Errorf("docker does not answer"))
	m.settle(t)
	running(t, done)
	m.set(true, nil)
	appendLog(t, path, "two\n")
	waitFor(t, out, l+"one\n"+l+"two\n")
	// Written just before the machine goes, without its end, not shown
	// yet: still shown.
	appendLog(t, path, "last\nhalf")
	m.set(false, nil)
	ended(t, done, stop)
	if want := l + "one\n" + l + "two\n" + l + "last\n" + l + "half\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
	if want := ui.Dim(removed) + "\n"; errOut.String() != want {
		t.Errorf("stderr %q, want %q", errOut.String(), want)
	}
}

// As vmchamp rm does it: the machine goes, then its logs.
func TestFollowLogsMachineAndLogsRemoved(t *testing.T) {
	dir := t.TempDir()
	script, bridge := filepath.Join(dir, "script"), filepath.Join(dir, "bridge")
	writeLog(t, script, "ran\n")
	writeLog(t, bridge, "ssh started\n")
	m := &fakeMachine{here: true}
	out, errOut, done, stop := followingMachine(t, m.there, logFile{name: "console", path: script, rotates: false}, logFile{name: "bridge", path: bridge, rotates: false})
	defer stop()
	waitFor(t, out, logLabel("console")+"ran\n"+logLabel("bridge")+"ssh started\n")
	m.set(false, nil)
	os.Remove(script)
	os.Remove(bridge)
	ended(t, done, stop)
	if !strings.HasSuffix(errOut.String(), ui.Dim(removed)+"\n") {
		t.Errorf("stderr %q", errOut.String())
	}
}

// Without a machine at the start (setup only) followLogs waits, for
// the logs and the machine; one that starts and is removed then ends
// it.
func TestFollowLogsNoMachineYet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	m := &fakeMachine{}
	l := logLabel("build")
	out, errOut, done, stop := followingMachine(t, m.there, logFile{name: "build", path: path, rotates: false})
	defer stop()
	waiting := l + ui.Dim("no log yet, waiting for it") + "\n"
	waitFor(t, errOut, waiting)
	m.settle(t)
	running(t, done)
	writeLog(t, path, "FROM debian\n")
	waitFor(t, out, l+"FROM debian\n")
	m.settle(t)
	running(t, done)
	m.set(true, nil)
	m.settle(t)
	running(t, done)
	appendLog(t, path, "done\n")
	waitFor(t, out, l+"FROM debian\n"+l+"done\n")
	m.set(false, nil)
	ended(t, done, stop)
	if want := waiting + ui.Dim(removed) + "\n"; errOut.String() != want {
		t.Errorf("stderr %q, want %q", errOut.String(), want)
	}
}

// waitFor waits until s holds want.
func waitFor(t *testing.T, s *syncBuilder, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if s.String() == want {
			return
		}
	}
	t.Fatalf("got %q, want %q", s.String(), want)
}

func appendLog(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// The labels are as wide as the longest name, so the lines align.
func TestLogLabel(t *testing.T) {
	for name, want := range map[string]string{
		"build":         "build         │ ",
		"console":       "console       │ ",
		"builder-net":   "builder-net   │ ",
		"bootstrap-net": "bootstrap-net │ ",
	} {
		if got := ui.Plain(logLabel(name)) + " "; got != want {
			t.Errorf("logLabel(%q) = %q, want %q", name, got, want)
		}
	}
}

// followLogs waits for a log that is not there yet, shows what is added,
// and reads one written anew from its start; each line after the label.
func TestFollowLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	l := logLabel("build")
	out, errOut, stop := following(t, logFile{name: "build", path: path, rotates: false})
	waitFor(t, errOut, l+ui.Dim("no log yet, waiting for it")+"\n")
	writeLog(t, path, "one\n")
	waitFor(t, out, l+"one\n")
	appendLog(t, path, "two\n")
	waitFor(t, out, l+"one\n"+l+"two\n")
	writeLog(t, path, "new\n") // truncated: a new build
	waitFor(t, out, l+"one\n"+l+"two\n"+l+"new\n")
	// Escape sequences go; a line without its end waits for a quiet poll.
	appendLog(t, path, "\x1b[31mred\x1b[0m\nhalf")
	waitFor(t, out, l+"one\n"+l+"two\n"+l+"new\n"+l+"red\n"+l+"half\n")
	if err := stop(); err != nil {
		t.Errorf("followLogs: %v", err)
	}
}

// With several logs: the end of each there, in their order, then the new
// lines of any as they come, each after its log's label; a log that
// shows up later is read from its start.
func TestFollowLogsSeveral(t *testing.T) {
	dir := t.TempDir()
	script, build, bridge := filepath.Join(dir, "script"), filepath.Join(dir, "build"), filepath.Join(dir, "bridge")
	var b strings.Builder
	for i := range logsTail + 5 {
		fmt.Fprintf(&b, "step %d\n", i)
	}
	writeLog(t, script, b.String())
	writeLog(t, bridge, "ssh started\n")
	ls, lb, lr := logLabel("console"), logLabel("build"), logLabel("bridge")
	out, errOut, stop := following(t, logFile{name: "console", path: script, rotates: false}, logFile{name: "build", path: build, rotates: false}, logFile{name: "bridge", path: bridge, rotates: false})
	var want strings.Builder
	for i := 5; i < logsTail+5; i++ {
		fmt.Fprintf(&want, "%sstep %d\n", ls, i)
	}
	want.WriteString(lr + "ssh started\n")
	waitFor(t, out, want.String())
	waitFor(t, errOut, lb+ui.Dim("no log yet, waiting for it")+"\n")

	writeLog(t, build, "FROM debian\nRUN apt-get update\n")
	want.WriteString(lb + "FROM debian\n" + lb + "RUN apt-get update\n")
	waitFor(t, out, want.String())
	appendLog(t, bridge, "open http://localhost:3000\n")
	want.WriteString(lr + "open http://localhost:3000\n")
	waitFor(t, out, want.String())
	appendLog(t, script, "done\n")
	want.WriteString(ls + "done\n")
	waitFor(t, out, want.String())
	if err := stop(); err != nil {
		t.Errorf("followLogs: %v", err)
	}
}

// Lines written to two logs at once stay whole, each after its own
// label and in its order.
func TestFollowLogsWholeLines(t *testing.T) {
	dir := t.TempDir()
	a, c := filepath.Join(dir, "a"), filepath.Join(dir, "c")
	writeLog(t, a, "a ready\n")
	writeLog(t, c, "c ready\n")
	out, _, stop := following(t, logFile{name: "console", path: a, rotates: false}, logFile{name: "bridge", path: c, rotates: false})
	// Only once following has begun: what is there before counts as the
	// logs' past, of which it shows only the end (logsTail lines). Under
	// load the goroutine can start after many lines were written.
	ready := logLabel("console") + "a ready\n" + logLabel("bridge") + "c ready\n"
	waitFor(t, out, ready)
	var wg sync.WaitGroup
	for _, path := range []string{a, c} {
		wg.Go(func() {
			for i := range 200 {
				appendLog(t, path, fmt.Sprintf("%s line %d\n", filepath.Base(path), i))
			}
		})
	}
	wg.Wait()
	for deadline := time.Now().Add(5 * time.Second); strings.Count(out.String(), "\n") < 402 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	stop()
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(out.String(), ready), "\n"), "\n")
	if len(lines) != 400 {
		t.Fatalf("%d lines, want 400", len(lines))
	}
	next := map[string]int{}
	for _, line := range lines {
		var label, name string
		switch {
		case strings.HasPrefix(line, logLabel("console")):
			label, name = logLabel("console"), "a"
		case strings.HasPrefix(line, logLabel("bridge")):
			label, name = logLabel("bridge"), "c"
		default:
			t.Fatalf("line without a label: %q", line)
		}
		if want := fmt.Sprintf("%s%s line %d", label, name, next[name]); line != want {
			t.Fatalf("got %q, want %q", line, want)
		}
		next[name]++
	}
}

// tailOffset is where the last n lines begin, the start if there are
// fewer.
func TestTailOffset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	writeLog(t, path, "a\nb\nc\n")
	for n, want := range map[int]int64{1: 4, 2: 2, 3: 0, 10: 0} {
		if got, err := tailOffset(path, n); err != nil || got != want {
			t.Errorf("tailOffset(%d) = %d, %v, want %d", n, got, err, want)
		}
	}
	writeLog(t, path, "a\nb")
	if got, _ := tailOffset(path, 1); got != 2 {
		t.Errorf("without the last end: %d, want 2", got)
	}
}

// -f is --follow, which does not go with --path.
func TestLogsCommandLine(t *testing.T) {
	_, stderr, code := runMain(t, "logs", "-f", "--path")
	if code != 2 || !strings.Contains(stderr, "--path and --follow do not go together") {
		t.Errorf("logs -f --path: exit %d, %q", code, stderr)
	}
	stdout, _, code := runMain(t, "logs", "--help")
	if code != 0 || !strings.Contains(stdout, "--follow") || !strings.Contains(stdout, "--build") {
		t.Errorf("logs --help: exit %d, %q", code, stdout)
	}
}

// A log that rotated: logParts has its rotated part first, only when it
// rotates and that is there; tailParts takes lines from it when the
// current part has too few; copyParts writes both in order.
func TestLogParts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".bridge.log")
	writeLog(t, path, "c1\nc2\n")
	if got := logParts(path, true); !slices.Equal(got, []string{path}) {
		t.Errorf("not rotated yet: %q", got)
	}
	var b strings.Builder
	for i := range 5 {
		fmt.Fprintf(&b, "o%d\n", i)
	}
	writeLog(t, bridge.Old(path), b.String())
	if got := logParts(path, false); !slices.Equal(got, []string{path}) {
		t.Errorf("does not rotate: %q", got)
	}
	parts := logParts(path, true)
	if !slices.Equal(parts, []string{bridge.Old(path), path}) {
		t.Fatalf("rotated: %q", parts)
	}
	for _, c := range []struct {
		n    int
		want []string
		more bool
	}{
		{1, []string{"c2"}, true},
		{2, []string{"c1", "c2"}, true},
		{4, []string{"o3", "o4", "c1", "c2"}, true},
		{7, []string{"o0", "o1", "o2", "o3", "o4", "c1", "c2"}, false},
		{10, []string{"o0", "o1", "o2", "o3", "o4", "c1", "c2"}, false},
	} {
		lines, more, err := tailParts(parts, c.n)
		if err != nil || !slices.Equal(lines, c.want) || more != c.more {
			t.Errorf("tailParts(%d) = %q more=%v %v, want %q more=%v", c.n, lines, more, err, c.want, c.more)
		}
	}
	var out strings.Builder
	if err := copyParts(&out, parts); err != nil || out.String() != b.String()+"c1\nc2\n" {
		t.Errorf("copyParts: %q %v", out.String(), err)
	}
	// The rotated part gone since: the rest.
	os.Remove(bridge.Old(path))
	out.Reset()
	if err := copyParts(&out, parts); err != nil || out.String() != "c1\nc2\n" {
		t.Errorf("copyParts without the rotated part: %q %v", out.String(), err)
	}
	if lines, _, err := tailParts(parts, 4); err != nil || !slices.Equal(lines, []string{"c1", "c2"}) {
		t.Errorf("tailParts without the rotated part: %q %v", lines, err)
	}
}

// The overview of a log just rotated shows the end of its rotated part
// too; the console's rotated part is of the same boot, shown before.
func TestLogsOverviewRotated(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	br, _ := p.BridgeLogFile()
	writeLog(t, bridge.Old(br), "old 1\nold 2\n")
	writeLog(t, br, "new 1\n")
	console, _ := consoleFile(engine.BackendVM)(p)
	writeLog(t, bridge.Old(console), "Linux version 6.12\n")
	writeLog(t, console, "login:\n")
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, sourcesOf(engine.BackendVM, logSources)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  old 1\n  old 2\n  new 1\n", "  Linux version 6.12\n  login:\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("overview has no %q:\n%s", want, out.String())
		}
	}
}

// Following a log that rotates: it starts with the end of the rotated
// part when the current one has few lines; at a rotation, what was
// written to the old file before comes first, then the new file from
// its start, nothing twice.
func TestFollowLogsRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".bridge.log")
	writeLog(t, bridge.Old(path), "older\n")
	writeLog(t, path, "one\n")
	l := logLabel("bridge")
	out, errOut, stop := following(t, logFile{name: "bridge", path: path, rotates: true})
	want := l + "older\n" + l + "one\n"
	waitFor(t, out, want)
	// Written and rotated within one poll: as the bridge does it.
	appendLog(t, path, "two\n")
	if err := os.Rename(path, bridge.Old(path)); err != nil {
		t.Fatal(err)
	}
	writeLog(t, path, "three\n")
	want += l + "two\n" + l + "three\n"
	waitFor(t, out, want)
	appendLog(t, path, "four\n")
	want += l + "four\n"
	waitFor(t, out, want)
	// Rotated, the new file not made yet for a while: no "no log yet".
	appendLog(t, path, "five\n")
	if err := os.Rename(path, bridge.Old(path)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, want+l+"five\n")
	time.Sleep(20 * logsPoll) // several polls without the new file
	writeLog(t, path, "six\n")
	want += l + "five\n" + l + "six\n"
	waitFor(t, out, want)
	if err := stop(); err != nil {
		t.Errorf("followLogs: %v", err)
	}
	if errOut.String() != "" {
		t.Errorf("stderr %q", errOut.String())
	}
}

// A log removed and made anew (another file): read from its start, even
// when the new one is longer than what was read of the old.
func TestFollowLogsMadeAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	writeLog(t, path, "a\n")
	l := logLabel("build")
	out, _, stop := following(t, logFile{name: "build", path: path, rotates: false})
	waitFor(t, out, l+"a\n")
	if err := os.Rename(path, path+".gone"); err != nil {
		t.Fatal(err)
	}
	writeLog(t, path, "first\nsecond\n")
	waitFor(t, out, l+"a\n"+l+"first\n"+l+"second\n")
	stop()
}
