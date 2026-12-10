package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Sections run in parallel, results in order; a panic becomes a Fail, a
// timeout a Warn, and neither affects the others.
func TestRunSections(t *testing.T) {
	// The slow ones only finish if all three run in parallel.
	var slowRun sync.WaitGroup
	slowRun.Add(3)
	slow := func(*check.Env) check.Section {
		slowRun.Done()
		slowRun.Wait()
		return check.Section{Title: "slow"}
	}
	fns := []func(*check.Env) check.Section{
		func(*check.Env) check.Section {
			return check.Section{Title: "fine", Items: []check.Item{{Status: check.OK, Label: "x"}}}
		},
		func(*check.Env) check.Section { panic("boom") },
		func(*check.Env) check.Section { time.Sleep(5 * time.Second); return check.Section{Title: "hung"} },
		func(*check.Env) check.Section { return check.Section{} },
		slow, slow, slow,
	}
	t0 := time.Now()
	got := runSections(&check.Env{}, fns, 200*time.Millisecond)
	if d := time.Since(t0); d > time.Second {
		t.Errorf("took %v: not at once, or the hung one was waited for", d)
	}
	if len(got) != len(fns) {
		t.Fatalf("%d sections: %+v", len(got), got)
	}
	if got[0].Title != "fine" || len(got[0].Items) != 1 {
		t.Errorf("fine: %+v", got[0])
	}
	if it := got[1].Items; len(it) != 1 || it[0].Status != check.Fail || !strings.Contains(it[0].Detail, "boom") || got[1].Title == "" {
		t.Errorf("panic: %+v", got[1])
	}
	if it := got[2].Items; len(it) != 1 || it[0].Status != check.Warn || got[2].Title == "" {
		t.Errorf("hung: %+v", got[2])
	}
	if got[3].Title == "" {
		t.Errorf("no title: %+v", got[3])
	}
	for _, s := range got[4:] {
		if s.Title != "slow" || len(s.Items) != 0 {
			t.Errorf("slow: %+v", s)
		}
	}
}

// goAt's deadline counts from the start, so values started together cost
// only the longest timeout.
func TestGoAt(t *testing.T) {
	t0 := time.Now()
	fast := goAt(time.Second, func() string { return "fast" })
	hung := goAt(50*time.Millisecond, func() string { time.Sleep(5 * time.Second); return "hung" })
	late := goAt(time.Second, func() int { time.Sleep(10 * time.Millisecond); return 7 })
	if v, ok := fast.wait(); !ok || v != "fast" {
		t.Errorf("fast: %q %v", v, ok)
	}
	if v, ok := hung.wait(); ok || v != "" {
		t.Errorf("hung: %q %v", v, ok)
	}
	if v, ok := late.wait(); !ok || v != 7 {
		t.Errorf("late: %d %v", v, ok)
	}
	if d := time.Since(t0); d > time.Second {
		t.Errorf("took %v", d)
	}
}

func TestSectionName(t *testing.T) {
	if got := sectionName(check.Host); got != "host" {
		t.Errorf("sectionName(check.Host) = %q", got)
	}
	if got := sectionName(check.Leftovers); got != "leftovers" {
		t.Errorf("sectionName(check.Leftovers) = %q", got)
	}
}

// fakeSectionsEnv makes runMain in the test binary call fakeSections first.
const fakeSectionsEnv = "VMCHAMP_TEST_FAKE_SECTIONS"

// fakeSections replaces check.Sections with three failing sections that
// report on stderr; each only finishes if all three run in parallel.
func fakeSections() {
	var fns []func(*check.Env) check.Section
	var started sync.WaitGroup
	started.Add(3)
	all := make(chan struct{})
	go func() { started.Wait(); close(all) }()
	for _, name := range []string{"one", "two", "three"} {
		fns = append(fns, func(*check.Env) check.Section {
			fmt.Fprintln(os.Stderr, "fake section ran: "+name)
			started.Done()
			detail := "fake failure"
			select {
			case <-all:
			case <-time.After(5 * time.Second):
				detail = "not at once"
			}
			return check.Section{Title: name, Items: []check.Item{{Status: check.Fail, Label: name, Detail: detail}}}
		})
	}
	check.Sections = fns
}

// status runs none of the host sections; self status runs them all in
// parallel, also outside a project, and exits 1 on failures.
func TestStatusLeavesHostToSelf(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv(fakeSectionsEnv, "1")
	t.Chdir(dir)

	stdout, stderr, code := runMain(t, "status")
	if code != 0 || strings.Contains(stderr, "fake section ran") || strings.Contains(stdout, "fake failure") {
		t.Errorf("status ran the host's sections: exit %d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "no settings") || !strings.Contains(stdout, "vmchamp setup") {
		t.Errorf("status: %s", stdout)
	}

	stdout, stderr, code = runMain(t, "self", "status")
	if code != 1 {
		t.Errorf("self status: exit %d, want 1\n%s\n%s", code, stdout, stderr)
	}
	for _, name := range []string{"one", "two", "three"} {
		if !strings.Contains(stderr, "fake section ran: "+name) || !strings.Contains(stdout, "error: "+name+": fake failure") {
			t.Errorf("self status did not run %s at once with the others:\n%s\n%s", name, stdout, stderr)
		}
	}
}

func TestSelfCommand(t *testing.T) {
	stdout, stderr, code := runMain(t, "self")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "vmchamp self COMMAND") || !strings.Contains(stdout, "status") {
		t.Errorf("self: exit %d, stderr %q\n%s", code, stderr, stdout)
	}
	stdout, _, code = runMain(t, "self", "status", "--help")
	for _, want := range []string{"vmchamp self status", "--verbose", "Examples:", "Exit 1"} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("self status --help lacks %q: exit %d\n%s", want, code, stdout)
		}
	}
	if _, stderr, code := runMain(t, "self", "nope"); code != 2 || !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("self nope: exit %d, %q", code, stderr)
	}
	if _, stderr, code := runMain(t, "nope"); code != 2 || !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("nope: exit %d, %q", code, stderr)
	}
	if _, stderr, code := runMain(t, "self", "status", "x"); code != 2 || !strings.Contains(stderr, "unexpected arguments") {
		t.Errorf("self status x: exit %d, %q", code, stderr)
	}
}

// The image line shows the base's age, and the rebuild threshold once it
// is two days away.
func TestImageAge(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	for _, c := range []struct {
		built   string
		snoozed string
		want    string
	}{
		{at(30 * time.Second), "", "built just now"},
		{at(time.Minute), "", "built 1m ago"},
		{at(16 * time.Minute), "", "built 16m ago"},
		{at(5 * time.Hour), "", "built 5h ago"},
		{at(3 * 24 * time.Hour), "", "built 3d ago"},
		{at(6 * 24 * time.Hour), "", "built 6d ago · start offers a rebuild at 7 days"},
		{at(9 * 24 * time.Hour), "", "built 9d ago · over 7 days, start offers a rebuild"},
		{at(9 * 24 * time.Hour), at(time.Hour), "built 9d ago · over 7 days · vmchamp self rebuild"},
		{"", "", "built at an unknown time"},
	} {
		_, line, _ := imageAge(c.built, "", engine.Base{Snoozed: c.snoozed}, now, "")
		got := ui.Plain(line)
		if got != c.want {
			t.Errorf("built %s, snoozed %q: %q, want %q", c.built, c.snoozed, got, c.want)
		}
	}
}

func TestStatusCommand(t *testing.T) {
	stdout, stderr, code := runMain(t, "status", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "vmchamp status") || !strings.Contains(stdout, "Read-only") || !strings.Contains(stdout, "--ssh-config") {
		t.Errorf("--help: exit %d, stderr %q\n%s", code, stderr, stdout)
	}
	_, stderr, code = runMain(t, "status", "a", "b")
	if code != 2 || !strings.Contains(stderr, `error: unexpected arguments ["a" "b"]`) || !strings.Contains(stderr, "  vmchamp status --help") {
		t.Errorf("extra: exit %d, stderr %q", code, stderr)
	}
	_, stderr, code = runMain(t, "status", "--x")
	if code != 2 || !strings.Contains(stderr, "unknown option --x") {
		t.Errorf("--x: exit %d, stderr %q", code, stderr)
	}
}

// target: a path is a directory; a bare name is a directory when no
// machine has that name, else a scratch machine with settings, else an
// error.
func TestTarget(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // no vm machines
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(dir)
	os.Mkdir(filepath.Join(dir, "app"), 0o755)
	ctx := context.Background()

	for _, arg := range []string{"", ".", "./app", "app"} {
		p, err := target(ctx, arg)
		want := filepath.Base(dir)
		if strings.Contains(arg, "app") {
			want = "app"
		}
		if err != nil || p.Dir == "" || filepath.Base(p.Dir) != want {
			t.Errorf("target(%q) = %+v, %v; want the directory %s", arg, p, err, want)
		}
	}

	if _, err := target(ctx, "toy"); err == nil || !strings.Contains(err.Error(), "vmchamp scratch -m toy") {
		t.Errorf("target(toy) without anything: %v", err)
	}
	path, err := project.Scratch("toy").SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if s := settings.Defaults(settings.DetectHost()); s.Save(path, "") != nil {
		t.Fatal(err)
	}
	if p, err := target(ctx, "toy"); err != nil || p.Dir != "" || p.Name != "toy" {
		t.Errorf("target(toy) with settings = %+v, %v; want the scratch machine", p, err)
	}
}

// The machine goes only with -m: a positional that is a directory (or a
// machine) is refused with the command line to use, exit 2.
func TestOldMachineArg(t *testing.T) {
	isolatedProject(t)
	dir := t.TempDir()
	t.Chdir(dir)
	os.Mkdir("app", 0o755)
	for _, c := range []struct{ args, want string }{
		{"start app", "vmchamp start -m app"},
		{"start --detach ./app", "vmchamp start -m ./app"},
		{"stop app", "vmchamp stop -m app"},
		{"pull app", "vmchamp pull -m app"},
		{"status app", "vmchamp status -m app"},
		{"logs --console app", "vmchamp logs -m app"},
		{"setup app cpus=2", "vmchamp setup -m app cpus=2"},
		{"rm --yes app", "vmchamp rm -m app"},
		{"rm -m x app", "vmchamp rm -m x -m app"},
		{"network app", "vmchamp network -m app"},
		{"network filtered app", "vmchamp network filtered -m app"},
		{"secret app", "vmchamp secret -m app"},
		{"secret add app tok /x", "vmchamp secret add -m app tok /x"},
		{"secret rm app tok", "vmchamp secret rm -m app tok"},
		{"filter app", "vmchamp filter -m app"},
		{"filter add app allow name/https x.com:443", "vmchamp filter add -m app allow name/https x.com:443"},
		{"filter rm app 2", "vmchamp filter rm -m app 2"},
		{"filter blocked app pypi", "vmchamp filter blocked -m app pypi"},
		{"filter blocked --clear app", "vmchamp filter blocked -m app"},
		{"filter test app github.com:22", "vmchamp filter test -m app github.com:22"},
		{"filter groups show app @debian", "vmchamp filter groups show -m app @debian"},
		{"features add app docker", "vmchamp features add -m app docker"},
		{"move app /tmp/new", "vmchamp move -m app /tmp/new"},
		{"move --relink app", "vmchamp move --relink -m app"},
		{"fork app h:src/app", "vmchamp fork -m app h:src/app"},
		{"scratch toy", "vmchamp scratch -m toy"},
		{"unattended status app", "vmchamp unattended status -m app"},
	} {
		args := strings.Fields(c.args)
		_, stderr, code := runMain(t, args...)
		if code != 2 || !strings.Contains(stderr, ": the machine goes with -m: "+c.want) {
			t.Errorf("%s: exit %d, stderr %q; want the hint %q", c.args, code, stderr, c.want)
		}
	}
	// Not a machine nor a directory: no hint.
	_, stderr, code := runMain(t, "status", "nope")
	if code != 2 || strings.Contains(stderr, "-m") || !strings.Contains(stderr, `unexpected arguments ["nope"]`) {
		t.Errorf("status nope: exit %d, stderr %q", code, stderr)
	}
	// A dir named like a subcommand or with = is a machine like any other.
	for _, d := range []string{"add", "my=app"} {
		os.Mkdir(d, 0o755)
	}
	if p, err := target(context.Background(), "add"); err != nil || filepath.Base(p.Dir) != "add" {
		t.Errorf("-m add: %+v, %v", p, err)
	}
	if p, err := target(context.Background(), "./my=app"); err != nil || filepath.Base(p.Dir) != "my=app" {
		t.Errorf("-m ./my=app: %+v, %v", p, err)
	}
}
