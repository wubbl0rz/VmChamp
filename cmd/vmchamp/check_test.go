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

// The sections run at once, in their order; one that panics is a Fail,
// one that takes longer than the timeout a Warn, the others unharmed.
func TestRunSections(t *testing.T) {
	// The slow ones end once all three run: one after the other, they
	// would take longer than the timeout.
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

// goAt's wait returns the value, or nothing once its timeout from the
// start has passed; values started together cost the longest timeout.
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

// fakeSectionsEnv makes the test binary's main (runMain) run fakeSections
// first.
const fakeSectionsEnv = "VMCHAMP_TEST_FAKE_SECTIONS"

// fakeSections puts in place of check.Sections three that say on stderr
// that they ran and fail: status must not run them, self status runs
// them all at once. Each ends once all three run; not at once, its
// failure is another.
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

// status runs none of self status's sections (check.Sections): only
// what touches the project; self status runs them all, at once, also
// outside a project, and exits 1 on their failures.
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
	if code != 0 || stderr != "" || !strings.Contains(stdout, "vmchamp self <command>") || !strings.Contains(stdout, "status") {
		t.Errorf("self: exit %d, stderr %q\n%s", code, stderr, stdout)
	}
	stdout, _, code = runMain(t, "self", "status", "--help")
	for _, want := range []string{"vmchamp self status", "--verbose", "Examples:", "More:"} {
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

// The image line: the base's age; from two days before start offers a
// rebuild, that threshold beside it.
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
	if code != 0 || stderr != "" || !strings.Contains(stdout, "vmchamp status") || !strings.Contains(stdout, "changes nothing") || !strings.Contains(stdout, "--ssh-config") {
		t.Errorf("--help: exit %d, stderr %q\n%s", code, stderr, stdout)
	}
	_, stderr, code = runMain(t, "status", "a", "b")
	if code != 2 || !strings.Contains(stderr, `error: unexpected arguments ["b"]`) || !strings.Contains(stderr, "  vmchamp status --help") {
		t.Errorf("extra: exit %d, stderr %q", code, stderr)
	}
	_, stderr, code = runMain(t, "status", "--x")
	if code != 2 || !strings.Contains(stderr, "unknown option --x") {
		t.Errorf("--x: exit %d, stderr %q", code, stderr)
	}
}

// target: a path is a directory, a bare name a directory of that name
// without a machine, else a scratch machine with settings, else an error.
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

	if _, err := target(ctx, "toy"); err == nil || !strings.Contains(err.Error(), "vmchamp scratch toy") {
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
