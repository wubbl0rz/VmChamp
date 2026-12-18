package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// A host dir given with a literal ~ (zsh's completion quotes it as \~,
// a user may quote it) is in the home: open makes the mount there, close
// finds it, and close's completion offers it as ~/….
func TestSSHFSTildeHostDir(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	t.Setenv("HOME", root)
	f := fakeSSHFS(t)
	if err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "/var/log", host: "~/sshfs"}); err != nil {
		t.Fatal(err)
	}
	if len(f.mounted) != 1 || mountedDir(f.mounted[0]) != filepath.Join(root, "sshfs") {
		t.Fatalf("mounted %q, want it at %s", f.mounted, filepath.Join(root, "sshfs"))
	}
	var b strings.Builder
	mountsComplete(context.Background(), &b, []string{"close", ""})
	if b.String() != "~/sshfs\t← /var/log\n" {
		t.Errorf("close's completion: %q", b.String())
	}
	var out strings.Builder
	if err := closeSSHFSDir(&out, "~/sshfs"); err != nil {
		t.Fatal(err)
	}
	if len(sshfsOf(p)) != 0 {
		t.Error("a literal ~/sshfs did not close the mount")
	}
}

func TestHostTilde(t *testing.T) {
	t.Setenv("HOME", "/h/me")
	for in, want := range map[string]string{
		"~": "/h/me", "~/a/b": "/h/me/a/b", "~x/a": "~x/a", "/abs": "/abs", "rel/~/x": "rel/~/x",
	} {
		if got := hostTilde(in); got != want {
			t.Errorf("hostTilde(%q) = %q, want %q", in, got, want)
		}
	}
}

// open's MACHINE_PATH: absolute only (no ~), the machine user's home
// (the machine's label) and /work; in a running machine its dirs, listed
// over its ssh entry; hidden ones only after a dot, names a shell would
// quote never.
func TestMachinePathCands(t *testing.T) {
	isolatedProject(t)
	p := project.At(t.TempDir())
	p.Name = "app"
	old := machineSubdirs
	t.Cleanup(func() { machineSubdirs = old })
	var asked []string
	machineSubdirs = func(_ context.Context, conf, alias, dir string) []string {
		asked = append(asked, dir)
		if !strings.HasSuffix(conf, "app.conf") || !strings.Contains(alias, "app") {
			t.Errorf("listed over %s, %s", conf, alias)
		}
		return map[string][]string{
			"/":            {"work", "var", "home", ".hidden", "a b", ""},
			"/home/champ/": {"src", ".cache", "build"},
		}[dir]
	}
	words := func(cs []cand) []string {
		var ws []string
		for _, c := range cs {
			ws = append(ws, c.word)
		}
		return ws
	}
	stopped := &engine.Machine{Name: "vmchamp-app", State: "exited", Labels: map[string]string{userLabel: "champ"}}
	running := &engine.Machine{Name: "vmchamp-app", State: "running", Labels: map[string]string{userLabel: "champ"}}
	ctx := context.Background()
	base := []string{"/home/champ/", "/work/"}
	for _, c := range []struct {
		m    *engine.Machine
		cur  string
		want []string
	}{
		{nil, "", []string{"/home/" + p.User + "/", "/work/"}},
		{stopped, "/", base},
		{running, "", base},
		{running, "/", append(slices.Clone(base), "/var/", "/home/")},
		{running, "/.", append(slices.Clone(base), "/.hidden/")},
		{running, "/home/champ/", append(slices.Clone(base), "/home/champ/src/", "/home/champ/build/")},
		{running, "/home/champ/.c", append(slices.Clone(base), "/home/champ/.cache/")},
		{running, "/nope/", base},
	} {
		got := words(machinePathCandsOf(ctx, p, c.m, c.cur))
		if !slices.Equal(got, c.want) {
			t.Errorf("%v %q: got %q, want %q", c.m != nil && c.m.State == "running", c.cur, got, c.want)
		}
		for _, w := range got {
			if strings.HasPrefix(w, "~") {
				t.Errorf("%q: a machine path with ~", w)
			}
		}
	}
	if slices.Contains(asked, "") {
		t.Error("listed with no dir")
	}
	// The real listing gives up within its timeout, never hangs.
	machineSubdirs = old
	conf := filepath.Join(t.TempDir(), "c.conf")
	os.WriteFile(conf, []byte("Host x\n  ProxyCommand sleep 30\n"), 0o600)
	start := time.Now()
	if got := machineSubdirs(ctx, conf, "x", "/"); got != nil {
		t.Errorf("got %q from a machine that does not answer", got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

// The listing script itself, run by a fake ssh in sh here: dirs only,
// hidden ones too, also when the last name is a file; nothing for a
// missing dir.
func TestMachineSubdirsScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("mounts open is Linux only")
	}
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	dir := t.TempDir()
	for _, d := range []string{"a b", ".h", "d"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "zz-file"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, ".zz-file"), nil, 0o644) // the last name
	got := machineSubdirs(context.Background(), "c.conf", "x", dir+"/")
	slices.Sort(got)
	if want := []string{".h", "a b", "d"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := machineSubdirs(context.Background(), "c.conf", "x", filepath.Join(dir, "nope")+"/"); got != nil {
		t.Errorf("a missing dir: %q", got)
	}
}
