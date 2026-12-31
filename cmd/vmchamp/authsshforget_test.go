package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// sshForgetTest is sshOwnTest with two projects of one setup that have no
// machine (no engine is asked), and a key file github and signing each.
func sshForgetTest(t *testing.T) (home string, p, q *project.Project, github, signing string) {
	t.Helper()
	sshOwnTest(t)
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	fakeBackends(t, 0)
	p = isolatedProject(t)
	q = project.At(t.TempDir())
	for _, pr := range []*project.Project{p, q} {
		mustSave(t, pr, &settings.Settings{Name: pr.Name, Backend: engine.BackendContainer})
	}
	keys := filepath.Join(t.TempDir(), "ssh")
	github, _ = testKeyFile(t, keys, "github")
	signing, _ = testKeyFile(t, keys, "signing")
	return home, p, q, github, signing
}

// recordNames are the names of the keys vmchamp has a record of.
func recordNames(t *testing.T) []string {
	t.Helper()
	recs, err := sshRecords()
	if err != nil {
		t.Fatal(err)
	}
	all, err := recs.All()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range all {
		names = append(names, r.Name)
	}
	return names
}

// loadedKeys are the names of the keys of recs the agent holds.
func loadedKeys(t *testing.T, fps map[string]string) []string {
	t.Helper()
	up, err := sshUpstream()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name, fp := range fps {
		if up.Loaded()[fp] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// rm of a machine forgets the ssh keys only it had: their records go and
// they leave the vmchamp ssh agent. A key another machine has stays, and
// goes with the last machine that has it. (rm left both: nothing could
// drop the records then, and auth ssh load kept loading the keys.)
func TestRmForgetsSSHKeys(t *testing.T) {
	home, p, q, github, signing := sshForgetTest(t)
	ctx := context.Background()
	for _, add := range []struct {
		p    *project.Project
		file string
	}{{p, github}, {q, github}, {p, signing}} {
		if err := sshAdd(ctx, io.Discard, add.p.Dir, add.file, "", false); err != nil {
			t.Fatal(err)
		}
	}
	recs, _ := sshRecords()
	fps := map[string]string{}
	for _, n := range []string{"github", "signing"} {
		rec, err := recs.Get(n)
		if err != nil {
			t.Fatal(err)
		}
		fps[n] = rec.Fingerprint
	}
	if got := loadedKeys(t, fps); !slices.Equal(got, []string{"github", "signing"}) {
		t.Fatalf("loaded before: %q", got)
	}
	out, err := plainOut(t, func() error { return rmOne(ctx, p, home, true, true) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "\nremoved settings, ssh key signing") {
		t.Errorf("rm said %q", out)
	}
	if got := recordNames(t); !slices.Equal(got, []string{"github"}) {
		t.Errorf("records after rm of the first machine: %q, want github (the other machine has it)", got)
	}
	if got := loadedKeys(t, fps); !slices.Equal(got, []string{"github"}) {
		t.Errorf("loaded after rm of the first machine: %q, want github", got)
	}
	out, err = plainOut(t, func() error { return rmOne(ctx, q, home, true, true) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "\nremoved settings, ssh key github") {
		t.Errorf("the second rm said %q", out)
	}
	if got, l := recordNames(t), loadedKeys(t, fps); len(got) != 0 || len(l) != 0 {
		t.Errorf("after rm of the last machine: records %q, loaded %q, want none", got, l)
	}
}

// An agent that does not answer does not fail rm: the record goes all the
// same, and a warning names the key and the command that unloads it.
func TestRmSSHAgentNoAnswer(t *testing.T) {
	home, p, _, github, _ := sshForgetTest(t)
	ctx := context.Background()
	if err := sshAdd(ctx, io.Discard, p.Dir, github, "", false); err != nil {
		t.Fatal(err)
	}
	up, _ := sshUpstream()
	if err := up.Stop(); err != nil {
		t.Fatal(err)
	}
	// In its place: something that takes the connection and says nothing.
	l, err := net.Listen("unix", up.Sock())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	out, err := plainOut(t, func() error { return rmOne(ctx, p, home, true, true) })
	if err != nil {
		t.Fatalf("rm with an agent that does not answer: %v", err)
	}
	if !strings.Contains(out, "\nremoved settings, ssh key github\nwarning: ssh key github may still be in the vmchamp ssh agent: ") ||
		!strings.HasSuffix(out, "\n  vmchamp auth ssh unload") {
		t.Errorf("rm said %q", out)
	}
	if got := recordNames(t); len(got) != 0 {
		t.Errorf("records left: %q", got)
	}
}

// auth ssh rm drops a key that no machine has (left by an rm before it
// forgot keys): it said "has no key" and left the record. A key that
// another machine has is not this machine's to remove.
func TestSSHRmOrphan(t *testing.T) {
	_, p, q, github, signing := sshForgetTest(t)
	ctx := context.Background()
	if err := sshAdd(ctx, io.Discard, q.Dir, github, "", false); err != nil {
		t.Fatal(err)
	}
	if err := sshAdd(ctx, io.Discard, q.Dir, signing, "", false); err != nil {
		t.Fatal(err)
	}
	recs, _ := sshRecords()
	rec, err := recs.Get("signing")
	if err != nil {
		t.Fatal(err)
	}
	// q loses signing without auth ssh rm: its record and the loaded key
	// stay behind.
	s := machineSettings(q)
	s.DropSSHKey("signing")
	mustSave(t, q, s)
	var b strings.Builder
	if err := sshRm(ctx, &b, p.Dir, "github"); err != nil || b.String() != p.Name+" has no key github\n" {
		t.Errorf("rm of a key of another machine: %v, %q", err, b.String())
	}
	b.Reset()
	if err := sshRm(ctx, &b, p.Dir, "signing"); err != nil || b.String() != "removed key signing · no machine had it: forgotten and out of the vmchamp ssh agent\n" {
		t.Errorf("rm of a key no machine has: %v, %q", err, b.String())
	}
	if got := recordNames(t); !slices.Equal(got, []string{"github"}) {
		t.Errorf("records: %q, want github", got)
	}
	if up, _ := sshUpstream(); up.Loaded()[rec.Fingerprint] {
		t.Error("signing is still loaded")
	}
	b.Reset()
	if err := sshRm(ctx, &b, p.Dir, "signing"); err != nil || b.String() != p.Name+" has no key signing\n" {
		t.Errorf("rm of a key that is gone: %v, %q", err, b.String())
	}
}

// rm --leftovers forgets the ssh keys of the settings it removes.
func TestLeftoversForgetSSHKeys(t *testing.T) {
	_, p, q, github, signing := sshForgetTest(t)
	ctx := context.Background()
	for _, add := range []struct {
		p    *project.Project
		file string
	}{{p, github}, {q, github}, {p, signing}} {
		if err := sshAdd(ctx, io.Discard, add.p.Dir, add.file, "", false); err != nil {
			t.Fatal(err)
		}
	}
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := removeLeftovers(ctx, []check.Leftover{{Item: check.Item{Label: p.Name, Detail: "settings"}, Paths: []string{path}}}, true, false, nil, &b, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(b.String(), "\nremoved 1 leftover, ssh key signing\n") {
		t.Errorf("rm --leftovers said %q", b.String())
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the settings are still there")
	}
	if got := recordNames(t); !slices.Equal(got, []string{"github"}) {
		t.Errorf("records: %q, want github", got)
	}
}
