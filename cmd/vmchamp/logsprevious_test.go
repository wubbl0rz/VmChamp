package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// logs --console --previous of a vm: the log the last start put aside, with
// its rotated part first; --path names its files; none is an error.
func TestLogsPrevious(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("backend = \""+engine.BackendVM+"\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	console, err := engine.ConsoleLog(engine.BackendVM, p.VM())
	if err != nil {
		t.Fatal(err)
	}
	writeLog(t, console, "this boot\n")
	args := func(more ...string) []string {
		return append([]string{"--console", "--previous", "-m", p.Dir}, more...)
	}
	if err := logs(ctx, args()); err == nil || err.Error() != p.Name+" has no console log of a boot before the last start" {
		t.Errorf("without one: %v", err)
	}
	prev := engine.PreviousConsole(console)
	if prev != console+".prev" {
		t.Errorf("the previous log is %s", prev)
	}
	writeLog(t, bridge.Old(prev), "older\n")
	writeLog(t, prev, "\x1b[1mKernel panic\x1b[0m\n")
	if got := stdoutOf(t, func() error { return logs(ctx, args()) }); got != "older\nKernel panic\n" {
		t.Errorf("--previous: %q", got)
	}
	if got := stdoutOf(t, func() error { return logs(ctx, args("--raw")) }); got != "older\n\x1b[1mKernel panic\x1b[0m\n" {
		t.Errorf("--previous --raw: %q", got)
	}
	if got := stdoutOf(t, func() error { return logs(ctx, args("--path")) }); got != bridge.Old(prev)+"\n"+prev+"\n" {
		t.Errorf("--previous --path: %q", got)
	}
	if got := stdoutOf(t, func() error { return logs(ctx, []string{"--console", "-m", p.Dir}) }); got != "this boot\n" {
		t.Errorf("--console: %q", got)
	}
}

// A container has no previous log: the error names the command that shows
// its earlier boots.
func TestLogsPreviousContainer(t *testing.T) {
	p := isolatedProject(t)
	text := "two boots\n"
	stubOutput(t, p, &text)
	for _, more := range [][]string{nil, {"--path"}} {
		err := logs(context.Background(), append([]string{"--console", "--previous", "-m", p.Dir}, more...))
		if err == nil || !strings.HasPrefix(ui.Plain(err.Error()), p.Name+" is a container machine: its output has the boots before too (vmchamp logs --console") {
			t.Errorf("%v: %v", more, err)
		}
	}
}

func TestLogsPreviousCommandLine(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"logs", "--previous"}, "error: --previous goes with --console and no other log"},
		{[]string{"logs", "--previous", "--bridge"}, "error: --previous goes with --console and no other log"},
		{[]string{"logs", "--previous", "--console", "--bridge"}, "error: --previous goes with --console and no other log"},
		{[]string{"logs", "--previous", "--console", "-f"}, "error: --previous and --follow do not go together"},
	} {
		_, stderr, code := runMain(t, c.args...)
		if code != 2 || !strings.HasPrefix(stderr, c.want) {
			t.Errorf("%q: exit %d, %q", c.args, code, stderr)
		}
	}
}

// --follow across a start of a vm: what the log got before the start put it
// aside comes first, then the new boot; no "no log yet" in between.
func TestFollowLogsVMStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	writeLog(t, path, "up\n")
	o, errOut, stop := following(t, logFile{name: "console", path: path, rotates: true})
	l := logLabel("console")
	waitFor(t, o, l+"up\n")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("Kernel panic\n")
	f.Close()
	if err := os.Rename(path, engine.PreviousConsole(path)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, o, l+"up\n"+l+"Kernel panic\n")
	writeLog(t, path, "Linux version\n")
	waitFor(t, o, l+"up\n"+l+"Kernel panic\n"+l+"Linux version\n")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if errOut.String() != "" {
		t.Errorf("stderr %q", errOut.String())
	}
}
