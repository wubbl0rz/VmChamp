package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// fakeTarget is a target host for fork's ssh: the remote command runs
// in sh here, with home as $HOME and a PATH without vmchamp, uname
// saying sys and machine. cut > 0 ends what ssh carries to it after
// cut bytes, as a broken connection does.
type fakeTarget struct {
	home, bin string
	cut       int64
	calls     []string
}

func newFakeTarget(t *testing.T, sys, machine string) *fakeTarget {
	t.Helper()
	root := t.TempDir()
	ft := &fakeTarget{home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin")}
	for _, d := range []string{ft.home, ft.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	uname := "#!/bin/sh\ncase \"$1\" in -s) echo " + sys + ";; -m) echo " + machine + ";; *) echo " + sys + " " + machine + ";; esac\n"
	if err := os.WriteFile(filepath.Join(ft.bin, "uname"), []byte(uname), 0o755); err != nil {
		t.Fatal(err)
	}
	old := forkSSH
	forkSSH = ft.ssh
	t.Cleanup(func() { forkSSH = old })
	oldTask := forkTask
	forkTask = func(name string) *ui.Task { return ui.NewLineTask(name, time.Now(), io.Discard, io.Discard) }
	t.Cleanup(func() { forkTask = oldTask })
	return ft
}

// thisTarget is a fake target of this binary's OS and architecture.
func thisTarget(t *testing.T) *fakeTarget {
	sys := map[string]string{"linux": "Linux", "darwin": "Darwin"}[runtime.GOOS]
	machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if sys == "" || machine == "" {
		t.Skip("no uname for " + runtime.GOOS + "/" + runtime.GOARCH)
	}
	return newFakeTarget(t, sys, machine)
}

func (ft *fakeTarget) ssh(ctx context.Context, host, remote string, in io.Reader, out io.Writer) error {
	ft.calls = append(ft.calls, remote)
	cmd := exec.CommandContext(ctx, "sh", "-c", remote)
	cmd.Env = []string{"HOME=" + ft.home, "PATH=" + ft.bin + ":/usr/bin:/bin"}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	broke := false
	if in != nil && ft.cut > 0 {
		in = io.MultiReader(io.LimitReader(in, ft.cut), readerFunc(func([]byte) (int, error) {
			broke = true
			return 0, io.EOF
		}))
	}
	cmd.Stdin = in
	err := cmd.Run()
	if broke {
		return errors.New("connection reset")
	}
	return err
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }

// fakeSelf makes forkSelf a small vmchamp that says this version.
func fakeSelf(t *testing.T) []byte {
	t.Helper()
	b := []byte("#!/bin/sh\n# " + strings.Repeat("x", 4000) + "\necho 'vmchamp " + version.String() + "'\n")
	p := filepath.Join(t.TempDir(), "vmchamp")
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	old := forkSelf
	forkSelf = func() (string, error) { return p, nil }
	t.Cleanup(func() { forkSelf = old })
	return b
}

// fakeSend is fork's stream to a target: none for "vmchamp", ok for
// any other path that is there; it records what it was called with.
type fakeSend struct{ used []string }

func (s *fakeSend) send(vmchamp string) (fork.Reply, error) {
	s.used = append(s.used, vmchamp)
	if vmchamp == "vmchamp" {
		return fork.Reply{}, &forkMissingError{"target did not answer as vmchamp (no vmchamp there)"}
	}
	if _, err := os.Stat(vmchamp); err != nil {
		return fork.Reply{}, err
	}
	return fork.Reply{OK: true, Dir: "/there"}, nil
}

// asker answers a, recording the questions.
type asker struct {
	a  bool
	qs []string
}

func (k *asker) ask(q string) (bool, error) {
	k.qs = append(k.qs, q)
	return k.a, nil
}

func (ft *fakeTarget) dest() string { return filepath.Join(ft.home, ".local/bin/vmchamp") }

// leftovers are the files in ~/.local/bin there.
func (ft *fakeTarget) leftovers(t *testing.T) []string {
	ents, _ := os.ReadDir(filepath.Join(ft.home, ".local/bin"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// No vmchamp there: fork asks, sends itself, checks it runs, and goes
// on with the one there; ~/.local/bin is not on the login PATH there:
// a hint.
func TestForkInstall(t *testing.T) {
	ft := thisTarget(t)
	self := fakeSelf(t)
	var s fakeSend
	k := &asker{a: true}
	var w bytes.Buffer
	r, err := forkReach(context.Background(), &w, "me@desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err != nil {
		t.Fatal(err)
	}
	if r.Dir != "/there" || len(s.used) != 2 || s.used[1] != ft.dest() {
		t.Fatalf("sent to %q, reply %+v", s.used, r)
	}
	if b, err := os.ReadFile(ft.dest()); err != nil || !bytes.Equal(b, self) {
		t.Fatalf("there: %v, %d bytes of %d", err, len(b), len(self))
	}
	if st, _ := os.Stat(ft.dest()); st.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", st.Mode())
	}
	if len(k.qs) != 1 || !strings.Contains(k.qs[0], "me@desktop has no vmchamp. Install this one (") ||
		!strings.Contains(k.qs[0], runtime.GOOS+"/"+runtime.GOARCH) || !strings.Contains(k.qs[0], "as ~/.local/bin/vmchamp there?") {
		t.Errorf("questions %q", k.qs)
	}
	if version.Dev() && !strings.Contains(k.qs[0], "a development build") {
		t.Errorf("a dev build not said: %q", k.qs[0])
	}
	out := w.String()
	for _, want := range []string{"installed vmchamp " + version.String() + " on me@desktop as ~/.local/bin/vmchamp", "~/.local/bin is not in your PATH on me@desktop; better add it to your shell's config there:", `export PATH="$HOME/.local/bin:$PATH"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if l := ft.leftovers(t); len(l) != 1 {
		t.Errorf("in ~/.local/bin: %q", l)
	}
}

// A login shell there finds it: no hint. --yes: no question.
func TestForkInstallYesOnPath(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	os.WriteFile(filepath.Join(ft.home, ".profile"), []byte(`PATH="$HOME/.local/bin:$PATH"`+"\n"), 0o644)
	var s fakeSend
	var w bytes.Buffer
	_, err := forkReach(context.Background(), &w, "desktop", &forkOpts{vmchamp: "vmchamp", yes: true}, func(string) (bool, error) {
		t.Fatal("asked despite --yes")
		return false, nil
	}, s.send)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ft.dest()); err != nil {
		t.Fatal(err)
	}
	if out := w.String(); !strings.Contains(out, "yes, --yes") || strings.Contains(out, "PATH") {
		t.Errorf("output:\n%s", out)
	}
}

// Another system there: refused, nothing asked nor sent.
func TestForkInstallOtherArch(t *testing.T) {
	ft := newFakeTarget(t, "Linux", "riscv64")
	fakeSelf(t)
	var s fakeSend
	k := &asker{a: true}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "does not run there (linux/riscv64)") || !strings.Contains(err.Error(), "README") {
		t.Fatalf("err %v", err)
	}
	if len(k.qs) > 0 || len(s.used) != 1 || len(ft.calls) != 1 {
		t.Errorf("asked %q, sent %q, ssh %d", k.qs, s.used, len(ft.calls))
	}
	if _, err := os.Lstat(ft.dest()); err == nil {
		t.Error("installed")
	}
}

// ~/.local/bin/vmchamp there, not on the PATH of ssh's commands: used
// as it is, nothing asked nor sent.
func TestForkInstallExisting(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	os.MkdirAll(filepath.Dir(ft.dest()), 0o755)
	if err := os.WriteFile(ft.dest(), []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var s fakeSend
	k := &asker{a: true}
	var w bytes.Buffer
	if _, err := forkReach(context.Background(), &w, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send); err != nil {
		t.Fatal(err)
	}
	if len(k.qs) > 0 || len(s.used) != 2 || s.used[1] != ft.dest() {
		t.Errorf("asked %q, sent %q", k.qs, s.used)
	}
	if b, _ := os.ReadFile(ft.dest()); string(b) != "#!/bin/sh\necho old\n" {
		t.Errorf("replaced: %q", b)
	}
	if !strings.Contains(w.String(), "using ~/.local/bin/vmchamp there") {
		t.Errorf("output %q", w.String())
	}

	// No program there (a directory): refused, never replaced.
	os.Remove(ft.dest())
	os.Mkdir(ft.dest(), 0o755)
	s.used = nil
	_, err := forkReach(context.Background(), &w, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "is no program") || len(k.qs) > 0 {
		t.Errorf("err %v, asked %q", err, k.qs)
	}
}

// No: a clean error, nothing there.
func TestForkInstallNo(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	var s fakeSend
	k := &asker{a: false}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.HasPrefix(err.Error(), "nothing forked: desktop has no vmchamp") {
		t.Fatalf("err %v", err)
	}
	if len(s.used) != 1 || len(ft.calls) != 1 {
		t.Errorf("sent %q, ssh %d", s.used, len(ft.calls))
	}
	if _, err := os.Lstat(filepath.Dir(ft.dest())); err == nil {
		t.Error("~/.local/bin made")
	}
}

// The connection breaks while the binary goes: nothing at the
// destination, no temp file left.
func TestForkInstallBroken(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	ft.cut = 2000
	var s fakeSend
	k := &asker{a: true}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "installing vmchamp on desktop failed") || !strings.Contains(err.Error(), "nothing is at ~/.local/bin/vmchamp there") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Lstat(ft.dest()); err == nil {
		t.Error("a partial vmchamp in place")
	}
	if l := ft.leftovers(t); len(l) > 0 {
		t.Errorf("left: %q", l)
	}
	if len(s.used) != 1 {
		t.Errorf("sent again: %q", s.used)
	}
}

// A binary that does not run there: not put in place.
func TestForkInstallDoesNotRun(t *testing.T) {
	ft := thisTarget(t)
	p := filepath.Join(t.TempDir(), "vmchamp")
	os.WriteFile(p, []byte("#!/bin/sh\necho 'cannot execute' >&2\nexit 126\n"), 0o755)
	old := forkSelf
	forkSelf = func() (string, error) { return p, nil }
	defer func() { forkSelf = old }()
	_, err := forkInstall(context.Background(), io.Discard, "desktop", true, nil)
	if err == nil || !strings.Contains(err.Error(), "does not run there: cannot execute") {
		t.Fatalf("err %v", err)
	}
	if l := ft.leftovers(t); len(l) > 0 {
		t.Errorf("left: %q", l)
	}
}

// --vmchamp given, or another error: no offer.
func TestForkReachNoOffer(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	k := &asker{a: true}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "/opt/vmchamp"}, k.ask, func(string) (fork.Reply, error) {
		return fork.Reply{}, &forkMissingError{"none"}
	})
	if err == nil || err.Error() != "none" || len(k.qs) > 0 || len(ft.calls) > 0 {
		t.Errorf("--vmchamp: %v, asked %q, ssh %d", err, k.qs, len(ft.calls))
	}
	_, err = forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, func(string) (fork.Reply, error) {
		return fork.Reply{}, &fork.RemoteError{Msg: "taken"}
	})
	if err == nil || err.Error() != "taken" || len(k.qs) > 0 || len(ft.calls) > 0 {
		t.Errorf("refused: %v, asked %q, ssh %d", err, k.qs, len(ft.calls))
	}
}

// ssh's exit: 127 none there (forkReach offers), 2 an older one (its
// self upgrade).
func TestForkErrorExit(t *testing.T) {
	exit := func(n string) error { return exec.Command("sh", "-c", "exit "+n).Run() }
	var miss *forkMissingError
	if err := forkError(fork.ErrNoReceiver, exit("127"), "desktop", "vmchamp"); !errors.As(err, &miss) || !strings.Contains(err.Error(), "no vmchamp there") {
		t.Errorf("127: %v", err)
	}
	err := forkError(fork.ErrNoReceiver, exit("2"), "desktop", "/home/u/.local/bin/vmchamp")
	if errors.As(err, &miss) || !strings.Contains(ui.Plain(err.Error()), "/home/u/.local/bin/vmchamp self upgrade · on desktop") {
		t.Errorf("2: %v", err)
	}
	if err := forkError(fork.ErrNoReceiver, exit("255"), "desktop", "vmchamp"); errors.As(err, &miss) {
		t.Errorf("255: %v", err)
	}
}

func TestGoArch(t *testing.T) {
	for in, want := range map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64", "armv7l": "arm", "i686": "386", "riscv64": "riscv64"} {
		if got := goArch(in); got != want {
			t.Errorf("goArch(%s) = %s, want %s", in, got, want)
		}
	}
	if goOS("Darwin") != "darwin" || goOS("Linux") != "linux" {
		t.Error("goOS")
	}
}

// TestForkNotFoundFilter: the shell's "vmchamp: not found" line of the
// first try is not shown; other ssh messages are, whole.
func TestForkNotFoundFilter(t *testing.T) {
	var b strings.Builder
	f := &notFoundFilter{w: &b}
	for _, c := range []string{"/bin/sh: 1: vmc", "hamp: not found\nWarning: Permanently added 'desktop'\n", "bash: line 1: vmchamp: command not found\n", "vmchamp: Command not found.\n", "tail"} {
		f.Write([]byte(c))
	}
	f.Flush()
	if got, want := b.String(), "Warning: Permanently added 'desktop'\ntail"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
