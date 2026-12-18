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

// fakeTarget is a target host for fork's ssh: remote commands run in sh
// here with home as $HOME, no vmchamp on PATH, and uname saying sys and
// machine. cut > 0 drops the connection after cut bytes.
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

// fakeSelf makes forkSelf a small vmchamp that prints this version.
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

// fakeSend fakes the stream: "vmchamp" is missing, any other existing path
// works; it records the calls.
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

// asker answers a and records the questions.
type asker struct {
	a  bool
	qs []string
}

func (k *asker) ask(q string) (bool, error) {
	k.qs = append(k.qs, q)
	return k.a, nil
}

func (ft *fakeTarget) dest() string { return filepath.Join(ft.home, ".local/bin/vmchamp") }

// leftovers are the files in the target's ~/.local/bin.
func (ft *fakeTarget) leftovers(t *testing.T) []string {
	ents, _ := os.ReadDir(filepath.Join(ft.home, ".local/bin"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// No vmchamp there: fork asks, sends itself, checks it runs, and uses it;
// a hint since ~/.local/bin is not on the target's login PATH.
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
	// This host's login PATH may have a vmchamp of its own (/etc/paths
	// gives a Mac's /usr/local/bin): then the hint names that one.
	hint := "hint: ~/.local/bin is not in your PATH on me@desktop"
	login := exec.Command("sh", "-lc", "command -v vmchamp")
	login.Env = []string{"HOME=" + ft.home, "PATH=" + ft.bin + ":/usr/bin:/bin"}
	if b, _ := login.Output(); strings.TrimSpace(string(b)) != "" {
		hint = "hint: vmchamp in a shell on me@desktop runs " + strings.TrimSpace(string(b)) + ", not the one just installed"
	}
	for _, want := range []string{"installed vmchamp " + version.String() + " on me@desktop as ~/.local/bin/vmchamp", hint} {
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

// Another architecture there: refused, nothing asked or sent.
func TestForkInstallOtherArch(t *testing.T) {
	ft := newFakeTarget(t, "Linux", "riscv64")
	fakeSelf(t)
	var s fakeSend
	k := &asker{a: true}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "does not run there (linux/riscv64)") || !strings.Contains(err.Error(), "install vmchamp there") {
		t.Fatalf("err %v", err)
	}
	if len(k.qs) > 0 || len(s.used) != 1 || len(ft.calls) != 1 {
		t.Errorf("asked %q, sent %q, ssh %d", k.qs, s.used, len(ft.calls))
	}
	if _, err := os.Lstat(ft.dest()); err == nil {
		t.Error("installed")
	}
}

// ~/.local/bin/vmchamp exists but not on ssh's PATH: used as is, nothing
// asked or sent.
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
	if !strings.Contains(w.String(), "using ~/.local/bin/vmchamp on desktop") {
		t.Errorf("output %q", w.String())
	}

	// Not a program (a directory): refused, never replaced.
	os.Remove(ft.dest())
	os.Mkdir(ft.dest(), 0o755)
	s.used = nil
	_, err := forkReach(context.Background(), &w, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "is no program") || len(k.qs) > 0 {
		t.Errorf("err %v, asked %q", err, k.qs)
	}
}

// Answering no: errNotInstalled (fork says "nothing forked"), nothing installed.
func TestForkInstallNo(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	var s fakeSend
	k := &asker{a: false}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if !errors.Is(err, errNotInstalled) {
		t.Fatalf("err %v", err)
	}
	if len(s.used) != 1 || len(ft.calls) != 1 {
		t.Errorf("sent %q, ssh %d", s.used, len(ft.calls))
	}
	if _, err := os.Lstat(filepath.Dir(ft.dest())); err == nil {
		t.Error("~/.local/bin made")
	}
}

// The connection breaks during the upload: nothing at the destination, no
// temp file left.
func TestForkInstallBroken(t *testing.T) {
	ft := thisTarget(t)
	fakeSelf(t)
	ft.cut = 2000
	var s fakeSend
	k := &asker{a: true}
	_, err := forkReach(context.Background(), io.Discard, "desktop", &forkOpts{vmchamp: "vmchamp"}, k.ask, s.send)
	if err == nil || !strings.Contains(err.Error(), "could not install vmchamp on desktop") || !strings.Contains(err.Error(), "nothing is at ~/.local/bin/vmchamp there") {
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

// A binary that does not run there is not put in place.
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

// --vmchamp given, or another error: no install offer.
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

// ssh exit 127: none there (forkReach offers to install); 2: an older one
// (self upgrade).
func TestForkErrorExit(t *testing.T) {
	exit := func(n string) error { return exec.Command("sh", "-c", "exit "+n).Run() }
	var miss *forkMissingError
	if err := forkError(fork.ErrNoReceiver, exit("127"), "desktop", "vmchamp"); !errors.As(err, &miss) || !strings.Contains(err.Error(), "desktop has no vmchamp") {
		t.Errorf("127: %v", err)
	}
	err := forkError(fork.ErrNoReceiver, exit("2"), "desktop", "/home/u/.local/bin/vmchamp")
	if errors.As(err, &miss) || !strings.Contains(ui.Plain(err.Error()), "/home/u/.local/bin/vmchamp self upgrade · on desktop") {
		t.Errorf("2: %v", err)
	}
	if err := forkError(fork.ErrNoReceiver, exit("255"), "desktop", "vmchamp"); errors.As(err, &miss) || err.Error() != "ssh to desktop failed" {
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

// The user's ssh config for the target does not get in the way: ssh -G
// shows what ssh would do with fork's arguments for a host whose entry
// has a RemoteCommand (ssh refuses a command then), forwards and a
// LocalCommand.
func TestForkSSHArgsOverConfig(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	conf := filepath.Join(t.TempDir(), "config")
	os.WriteFile(conf, []byte("Host desktop\n  RemoteCommand tmux new -A -s main\n  RequestTTY force\n  LocalForward 8080 127.0.0.1:80\n"+
		"  ExitOnForwardFailure yes\n  PermitLocalCommand yes\n  LocalCommand touch /tmp/x\n"), 0o600)
	args := forkSSHArgs("desktop", "vmchamp internal fork-receive")
	out, err := exec.Command("ssh", append([]string{"-G", "-F", conf}, args...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, bad := range []string{"remotecommand tmux", "localforward", "permitlocalcommand yes", "requesttty force"} {
		if strings.Contains(got, bad) {
			t.Errorf("ssh would use %q:\n%s", bad, got)
		}
	}
}

// --vmchamp ~/… is in the home of the ssh user there, as the shell takes
// it unquoted; any other path as it is, one word.
func TestForkRemoteCmd(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "my bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "vm'champ"), []byte("#!/bin/sh\necho ran \"$@\"\n"), 0o755)
	for _, v := range []string{"~/my bin/vm'champ", filepath.Join(bin, "vm'champ")} {
		cmd := exec.Command("sh", "-c", forkRemoteCmd(v, "internal fork-receive"))
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "ran internal fork-receive\n" {
			t.Errorf("%s: %q, %v", v, out, err)
		}
	}
}

// The shell's "vmchamp: not found" from the first try is hidden; other ssh
// messages are shown in full.
func TestForkNotFoundFilter(t *testing.T) {
	var b strings.Builder
	f := &notFoundFilter{w: &b}
	for _, c := range []string{"/bin/sh: 1: vmc", "hamp: not found\nWarning: Permanently added 'desktop'\n", "bash: line 1: vmchamp: command not found\n", "vmchamp: Command not found.\n", "vmchamp internal: for vmchamp's own use\n", "tail"} {
		f.Write([]byte(c))
	}
	f.Flush()
	if got, want := b.String(), "Warning: Permanently added 'desktop'\ntail"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
