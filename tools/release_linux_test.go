package tools

// Tests of tools/release.sh's questions and tools download. Each run is
// in its own temp git repo with stubs and a PATH of fakes: no real
// minisign, go or curl is reachable, so nothing can be signed,
// downloaded or tagged outside it. nfpm is a fake too.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The real programs release.sh and its stubs use (fakes replace go,
// minisign and curl).
var realTools = []string{
	"sh", "git", "xz", "tar", "gzip", "sha256sum", "sed", "awk", "grep", "cut", "od",
	"base64", "tr", "wc", "df", "mkdir", "rm", "mv", "chmod", "cat", "dirname",
	"head", "tail", "uname", "du", "env", "date", "ls", "sort",
	"id", "stat", "sleep", "rmdir", "cp",
}

type sandbox struct {
	// rt is XDG_RUNTIME_DIR, a folder on tmpfs.
	repo, bin, rt string
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// newSandbox: a repo with release.sh, stubs that pass the preflight and
// a bin folder of real tools without the ones named in leave.
func newSandbox(t *testing.T, leave ...string) *sandbox {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("release.sh runs on Linux")
	}
	d := t.TempDir()
	s := &sandbox{repo: filepath.Join(d, "repo"), bin: filepath.Join(d, "bin"), rt: tmpfsDir(t)}
	if err := os.MkdirAll(s.bin, 0o755); err != nil {
		t.Fatal(err)
	}
outer:
	for _, n := range realTools {
		for _, l := range leave {
			if n == l {
				continue outer
			}
		}
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("no %s here", n)
		}
		if err := os.Symlink(p, filepath.Join(s.bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("release.sh")
	if err != nil {
		t.Fatal(err)
	}
	gomod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	relgo, err := os.ReadFile("../internal/upgrade/release.go")
	if err != nil {
		t.Fatal(err)
	}
	r := s.repo
	write(t, filepath.Join(r, "tools/release.sh"), string(script), 0o755)
	write(t, filepath.Join(r, "go.mod"), string(gomod), 0o644)
	write(t, filepath.Join(r, "internal/upgrade/release.go"), string(relgo), 0o644)
	write(t, filepath.Join(r, "tools/changelog.sh"), "#!/bin/sh\ncase $1 in count) echo 1 ;; notes) echo \"## $2\" ;; release) echo 'test guard: past go on' >&2; exit 1 ;; esac\n", 0o755)
	write(t, filepath.Join(r, "tools/vmassets.sh"), "#!/bin/sh\ncase $1 in get) mkdir -p internal/engine/vmassets && echo bundle >internal/engine/vmassets/vmassets-$3.tar.xz ;; *) echo 'cache stub bundle' ;; esac\n", 0o755)
	write(t, filepath.Join(r, "tools/sources.sh"), "#!/bin/sh\ncase $1 in --check) echo 'stub sources' ;; *) echo sources >\"$2/vmchamp-$1-sources.tar.xz\" ;; esac\n", 0o755)
	write(t, filepath.Join(r, "THIRD-PARTY-GO.txt"), "licences stub\n", 0o644)
	write(t, filepath.Join(r, "THIRD-PARTY.md"), "third party stub\n", 0o644)
	write(t, filepath.Join(r, "LICENSE"), "licence stub\n", 0o644)
	nfpmYAML, err := os.ReadFile("nfpm.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r, "tools/nfpm.yaml"), string(nfpmYAML), 0o644)
	write(t, filepath.Join(r, ".gitignore"), "build/\ninternal/engine/vmassets/*.tar.xz\n", 0o644)
	// go: the version go.mod wants, unless FAKE_GO names another.
	want := ""
	for _, l := range strings.Split(string(gomod), "\n") {
		if v, ok := strings.CutPrefix(l, "toolchain "); ok {
			want = v
		} else if v, ok := strings.CutPrefix(l, "go "); ok && want == "" {
			want = "go" + v
		}
	}
	// go build -o <file> writes a fake binary, which prints the vmchamp
	// its completion runs (itself, or that of --path) and its args.
	s.fake("go", `#!/bin/sh
if [ "$1" = build ]; then
	while [ $# -gt 0 ]; do
		if [ "$1" = -o ]; then
			printf '#!/bin/sh\nexe=$0\nif [ "$1 $2" = "completion --path" ]; then exe=$3; shift 3; set -- completion "$@"; fi\necho "$exe $*"\n' >"$2"
			chmod 755 "$2"
		fi
		shift
	done
	exit 0
fi
[ "$*" = 'env GOVERSION' ] && echo "${FAKE_GO:-`+want+`}"
`)
	// minisign -S copies the key it was given to $FAKE_SIGNED and writes
	// a .minisig2; -V fails while the key is still there (it must be
	// deleted right after signing) and with FAKE_VERIFY=fail.
	s.fake("minisign", `#!/bin/sh
case $1 in
-v) echo "minisign ${FAKE_MINISIGN:-2.0.1}" ;;
-S)
	[ -n "${FAKE_SIGNED:-}" ] || { echo 'fake minisign: no signing in this test' >&2; exit 1; }
	while [ $# -gt 0 ]; do
		case $1 in -s) k=$2 ;; -m) m=$2 ;; esac
		shift
	done
	cat "$k" >"$FAKE_SIGNED"
	echo sig >"$m.minisig2"
	;;
-V)
	if [ -e "$XDG_RUNTIME_DIR/vmchamp-release/minisign.key" ]; then
		echo 'fake minisign: the key is still there at -V' >&2
		exit 1
	fi
	[ "${FAKE_VERIFY:-}" != fail ] || { echo 'fake minisign: bad signature' >&2; exit 1; }
	echo 'fake minisign: verified'
	;;
esac
`)
	// nfpm package, in the staging folder: checks what is staged and
	// writes "<packager> <version>" as the package.
	s.fake("nfpm", `#!/bin/sh
case $1 in --version) echo 'GitVersion:    2.49.0'; exit 0 ;; package) ;; *) exit 2 ;; esac
while [ $# -gt 0 ]; do
	case $1 in -f) f=$2 ;; -p) p=$2 ;; -t) o=$2 ;; esac
	shift
done
[ -f "$f" ] || { echo "fake nfpm: no config $f" >&2; exit 1; }
for x in vmchamp LICENSE THIRD-PARTY.md THIRD-PARTY-GO.txt; do [ -s $x ] || { echo "fake nfpm: no $x" >&2; exit 1; }; done
grep -qx '/usr/bin/vmchamp completion bash' vmchamp.bash && grep -qx '/usr/bin/vmchamp completion zsh' _vmchamp &&
	grep -qx '/usr/bin/vmchamp completion fish' vmchamp.fish ||
	{ echo 'fake nfpm: no completions running /usr/bin/vmchamp' >&2; exit 1; }
! grep -qF -e "$PWD" -e .packages vmchamp.bash _vmchamp vmchamp.fish ||
	{ echo 'fake nfpm: a completion names the build path' >&2; exit 1; }
echo "$p $VMCHAMP_VERSION" >"$o"
`)
	// curl: -o <file> gets FAKE_CURL_BODY; else it fails (GitHub's latest).
	s.fake("curl", `#!/bin/sh
out=
while [ $# -gt 0 ]; do
	case $1 in -o) out=$2; shift ;; esac
	shift
done
[ -n "$out" ] && [ -n "${FAKE_CURL_BODY:-}" ] || exit 6
printf '%s' "$FAKE_CURL_BODY" >"$out"
`)
	for _, c := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", c...)
		cmd.Dir = r
		cmd.Env = s.env(nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", c, err, out)
		}
	}
	return s
}

func (s *sandbox) fake(name, content string) {
	_ = os.WriteFile(filepath.Join(s.bin, name), []byte(content), 0o755)
}

func (s *sandbox) env(extra []string) []string {
	home := filepath.Join(filepath.Dir(s.repo), "home")
	return append([]string{
		"PATH=" + s.bin, "HOME=" + home, "LC_ALL=C", "XDG_RUNTIME_DIR=" + s.rt,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	}, extra...)
}

// run runs release.sh with stdin /dev/null (no terminal).
func (s *sandbox) run(t *testing.T, extra []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.repo, "tools/release.sh"), args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(extra)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// untouched: no tag, no new commit, nothing installed.
func (s *sandbox) untouched(t *testing.T) {
	t.Helper()
	for _, c := range [][]string{{"tag", "-l"}, {"rev-list", "--count", "HEAD"}} {
		cmd := exec.Command("git", c...)
		cmd.Dir = s.repo
		cmd.Env = s.env(nil)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", c, err, out)
		}
		if c[0] == "tag" && len(out) != 0 || c[0] == "rev-list" && strings.TrimSpace(string(out)) != "1" {
			t.Errorf("git %v: %s", c, out)
		}
	}
	for _, f := range []string{"bin/minisign", "go"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(s.repo), "home/.cache/vmchamp-release", f)); err == nil {
			t.Errorf("%s was installed", f)
		}
	}
}

func mustFail(t *testing.T, out string, err error, want ...string) {
	t.Helper()
	t.Logf("release.sh: %v\n%s", err, out)
	if err == nil {
		t.Fatalf("release.sh went through:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func TestReleaseMissingToolNoTerminal(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_MINISIGN=0.12", "FAKE_GO=go1.25.5"}, "v9.9.9")
	mustFail(t, out, err, "missing: minisign 2 (have 0.12), go ", "(have go1.25.5)",
		"no terminal to answer: pass --install-tools")
	s.untouched(t)
}

func TestReleaseMissingToolDryRun(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_MINISIGN=0.12"}, "--dry-run", "v9.9.9")
	mustFail(t, out, err, "error: missing: minisign 2 (have 0.12)", "--install-tools")
	s.untouched(t)
}

func TestReleaseMissingDistroTool(t *testing.T) {
	s := newSandbox(t, "xz")
	out, err := s.run(t, nil, "--install-tools", "v9.9.9")
	want := "missing: xz"
	if b, _ := os.ReadFile("/etc/os-release"); strings.Contains(string(b), "ID=debian") || strings.Contains(string(b), "ID=ubuntu") {
		want = "sudo apt install xz-utils"
	} else if strings.Contains(string(b), "ID=fedora") {
		want = "sudo dnf install xz"
	}
	mustFail(t, out, err, "missing: xz", want)
	if strings.Contains(out, "downloading") {
		t.Errorf("downloads for a distribution's tool:\n%s", out)
	}
	s.untouched(t)
}

func TestReleaseGoOnNoTerminal(t *testing.T) {
	s := newSandbox(t)
	// The preflight passes; "go on?" has no terminal to ask.
	out, err := s.run(t, nil, "v9.9.9")
	mustFail(t, out, err, "release v9.9.9", "go on? · no terminal to answer: pass --yes")
	s.untouched(t)
	// --dry-run stops before the question.
	if out, err := s.run(t, nil, "--dry-run", "v9.9.9"); err != nil || strings.Contains(out, "--yes") {
		t.Errorf("--dry-run: %v\n%s", err, out)
	}
	s.untouched(t)
}

// nfpm is not downloaded: the preflight names it with mise.
func TestReleaseNoNfpm(t *testing.T) {
	s := newSandbox(t)
	_ = os.Remove(filepath.Join(s.bin, "nfpm"))
	out, err := s.run(t, nil, "--dry-run", "v9.9.9")
	mustFail(t, out, err, "error: missing: nfpm (makes the .deb and the .rpm)", "mise use -g nfpm")
	s.untouched(t)
}

// rpm has no "-" in a version.
func TestReleaseDashInPrerelease(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, nil, "--dry-run", "v9.9.9-rc-1")
	mustFail(t, out, err, "v9.9.9-rc-1 has a \"-\" in its pre-release", "use dots: v9.9.9-rc.1")
	if out, err := s.run(t, nil, "--dry-run", "v9.9.9-rc.1"); err != nil || !strings.Contains(out, "nfpm 2.49.0") {
		t.Errorf("v9.9.9-rc.1: %v\n%s", err, out)
	}
}

func TestReleaseInstallWrongSum(t *testing.T) {
	switch runtime.GOARCH {
	case "amd64", "arm64":
	default:
		t.Skip("no download pinned for " + runtime.GOARCH)
	}
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_MINISIGN=0.12", "FAKE_CURL_BODY=not minisign"}, "--install-tools", "v9.9.9")
	mustFail(t, out, err, "downloading https://github.com/jedisct1/minisign/", "tools/release.sh pins", ": not installed")
	s.untouched(t)
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.repo), "home/.cache/vmchamp-release/dl/minisign.tar.gz")); err == nil {
		t.Error("the download with the wrong sum was kept")
	}
}

// tmpfsDir: a new folder on tmpfs (the runtime folder or /dev/shm), as
// release.sh wants for the key; the test is skipped without one.
func tmpfsDir(t *testing.T) string {
	t.Helper()
	for _, base := range []string{os.Getenv("XDG_RUNTIME_DIR"), "/run/user/" + strconv.Itoa(os.Getuid()), "/dev/shm"} {
		if base == "" || !onTmpfs(base) {
			continue
		}
		d, err := os.MkdirTemp(base, "release-test-")
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(d) })
		return d
	}
	t.Skip("no tmpfs folder here")
	return ""
}

func onTmpfs(dir string) bool {
	var st syscall.Statfs_t
	return syscall.Statfs(dir, &st) == nil && st.Type == 0x01021994 // TMPFS_MAGIC
}

func (s *sandbox) git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(nil)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// syncBuf: release.sh's output while it runs.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// started: release.sh running in the background (stdin /dev/null).
type started struct {
	cmd  *exec.Cmd
	out  *syncBuf
	done chan error
}

func (s *sandbox) start(t *testing.T, extra []string, args ...string) *started {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.repo, "tools/release.sh"), args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(extra)
	r := &started{cmd: cmd, out: &syncBuf{}, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = r.out, r.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { r.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		r.done <- <-r.done
	})
	return r
}

// waitFor: until the output has want (or release.sh ended).
func (r *started) waitFor(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if strings.Contains(r.out.String(), want) {
			return
		}
		select {
		case err := <-r.done:
			r.done <- err
			t.Fatalf("release.sh ended (%v) before %q:\n%s", err, want, r.out)
		default:
		}
	}
	t.Fatalf("no %q after 60 s:\n%s", want, r.out)
}

func (r *started) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(60 * time.Second):
		t.Fatalf("release.sh still runs after 60 s:\n%s", r.out)
		return nil
	}
}

// An SLH-DSA secret key as far as release.sh reads it: "SL", encrypted
// ("Sc"), so its key ID is not compared.
const fakeKey = "untrusted comment: test\nU0xTYzAwMDAwMDAwMDAwMDAwMDA=\n"

// releasable: a sandbox with HEAD tagged v9.9.9 (so no changelog commit
// and no tag is made).
func releasable(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.git(t, "tag", "v9.9.9")
	return s
}

func (s *sandbox) keyPaths() (dir, key string) {
	dir = filepath.Join(s.rt, "vmchamp-release")
	return dir, filepath.Join(dir, "minisign.key")
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Errorf("%s is still there", path)
	}
}

func there(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s was deleted: %v", path, err)
	}
}

func TestReleaseWaitsForKeySignsDeletes(t *testing.T) {
	s := releasable(t)
	dir, key := s.keyPaths()
	beside := filepath.Join(s.rt, "other")
	write(t, beside, "x", 0o600)
	signed := filepath.Join(t.TempDir(), "signed")
	r := s.start(t, []string{"FAKE_SIGNED=" + signed}, "--yes")
	r.waitFor(t, "waiting for the minisign key at "+key)
	r.waitFor(t, "copy it now, e.g.: scp ~/.minisign/minisign2.key ")
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("key folder: %v %v", fi, err)
	}
	// Still waiting a bit later: no key, no signature yet.
	time.Sleep(1500 * time.Millisecond)
	if strings.Contains(r.out.String(), "is there") {
		t.Fatalf("went on without a key:\n%s", r.out)
	}
	write(t, key, fakeKey, 0o600)
	if err := r.wait(t); err != nil {
		t.Fatalf("release.sh: %v\n%s", err, r.out)
	}
	out := r.out.String()
	t.Log(out)
	for _, w := range []string{"key " + key + " is there", "deleted the key " + key, "fake minisign: verified", "release v9.9.9 in build/release/v9.9.9"} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q", w)
		}
	}
	if b, err := os.ReadFile(signed); err != nil || string(b) != fakeKey {
		t.Errorf("minisign signed with %q (%v), want the key copied", b, err)
	}
	there(t, filepath.Join(s.repo, "build/release/v9.9.9/SHA256SUMS.minisig2"))
	// The packages: made by nfpm, in the sums and the list to publish.
	rel := filepath.Join(s.repo, "build/release/v9.9.9")
	sums, _ := os.ReadFile(filepath.Join(rel, "SHA256SUMS"))
	for f, want := range map[string]string{"vmchamp_9.9.9_amd64.deb": "deb 9.9.9\n", "vmchamp-9.9.9-1.x86_64.rpm": "rpm 9.9.9\n"} {
		if b, err := os.ReadFile(filepath.Join(rel, f)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v, want %q", f, b, err, want)
		}
		if !strings.Contains(string(sums), "  "+f+"\n") {
			t.Errorf("SHA256SUMS lacks %s:\n%s", f, sums)
		}
		if !strings.Contains(out, "  "+f+" (") || !strings.Contains(out, "build/release/v9.9.9/"+f) {
			t.Errorf("output lacks %s", f)
		}
	}
	gone(t, filepath.Join(rel, ".packages"))
	if !strings.Contains(out, "tools/repo.sh") {
		t.Error("output does not name tools/repo.sh")
	}
	gone(t, key)
	gone(t, dir)
	there(t, beside)
	there(t, s.rt)
}

// A key there before the run is taken at once.
func TestReleaseKeyThereAlready(t *testing.T) {
	s := releasable(t)
	_, key := s.keyPaths()
	write(t, key, fakeKey, 0o600)
	out, err := s.run(t, []string{"FAKE_SIGNED=" + filepath.Join(t.TempDir(), "signed")}, "--yes")
	t.Log(out)
	if err != nil || strings.Contains(out, "waiting for") {
		t.Fatalf("release.sh: %v", err)
	}
	gone(t, key)
}

// A failure after the key came and one before (the preflight) delete
// it, and nothing else.
func TestReleaseKeyDeletedOnFailure(t *testing.T) {
	t.Run("verify", func(t *testing.T) {
		s := releasable(t)
		dir, key := s.keyPaths()
		write(t, key, fakeKey, 0o600)
		keep := filepath.Join(dir, "keep")
		write(t, keep, "x", 0o600)
		out, err := s.run(t, []string{"FAKE_SIGNED=" + filepath.Join(t.TempDir(), "signed"), "FAKE_VERIFY=fail"}, "--yes")
		mustFail(t, out, err, "the signature does not verify")
		gone(t, key)
		there(t, keep)
	})
	t.Run("sign", func(t *testing.T) {
		s := releasable(t)
		_, key := s.keyPaths()
		write(t, key, fakeKey, 0o600)
		out, err := s.run(t, nil, "--yes") // no FAKE_SIGNED: -S fails
		mustFail(t, out, err, "minisign could not sign")
		gone(t, key)
	})
	t.Run("not a key", func(t *testing.T) {
		s := releasable(t)
		_, key := s.keyPaths()
		write(t, key, "untrusted comment: text\naGVsbG8=\n", 0o600)
		out, err := s.run(t, nil, "--yes")
		mustFail(t, out, err, "is no minisign secret key")
		gone(t, key)
	})
	t.Run("preflight", func(t *testing.T) {
		s := releasable(t)
		dir, key := s.keyPaths()
		write(t, key, fakeKey, 0o600)
		write(t, filepath.Join(s.repo, "untracked"), "x", 0o644)
		out, err := s.run(t, nil, "--yes")
		mustFail(t, out, err, "the tree has 1 changed or untracked files")
		gone(t, key)
		gone(t, dir)
	})
}

// Ctrl+C (INT), TERM and HUP while it waits end it and delete what came.
func TestReleaseKeyDeletedOnSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			s := releasable(t)
			dir, key := s.keyPaths()
			r := s.start(t, []string{"FAKE_SIGNED=" + filepath.Join(t.TempDir(), "signed")}, "--yes")
			r.waitFor(t, "waiting for the minisign key")
			// An empty file is no complete key: it waits on.
			write(t, key, "", 0o600)
			keep := filepath.Join(dir, "keep")
			write(t, keep, "x", 0o600)
			time.Sleep(1200 * time.Millisecond)
			if err := r.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err := r.wait(t)
			t.Logf("release.sh: %v\n%s", err, r.out)
			if err == nil {
				t.Fatal("release.sh went through")
			}
			gone(t, key)
			there(t, keep)
		})
	}
}

func TestReleaseKeyWaitTimeout(t *testing.T) {
	s := releasable(t)
	dir, key := s.keyPaths()
	out, err := s.run(t, []string{"FAKE_SIGNED=" + filepath.Join(t.TempDir(), "signed")}, "--yes", "--key-wait", "2")
	mustFail(t, out, err, "waiting for the minisign key at "+key+" (at most 2 s", "no complete key at "+key+" after 2 s (nothing signed)")
	gone(t, dir)
	out, err = s.run(t, nil, "--key-wait", "soon")
	mustFail(t, out, err, "--key-wait takes seconds")
}

func TestReleaseKeyNotOnTmpfs(t *testing.T) {
	s := releasable(t)
	disk := t.TempDir()
	if onTmpfs(disk) {
		t.Skip("the temp folder is on tmpfs")
	}
	out, err := s.run(t, []string{"XDG_RUNTIME_DIR=" + disk}, "--yes", "--key-wait", "1")
	mustFail(t, out, err, disk+"/vmchamp-release/minisign.key: not on tmpfs", "not in RAM (tmpfs): the signing key must not touch a disk")
	gone(t, filepath.Join(disk, "vmchamp-release"))
}

// --dry-run neither waits, nor makes the folder, nor deletes a key.
func TestReleaseKeyDryRun(t *testing.T) {
	s := releasable(t)
	dir, key := s.keyPaths()
	out, err := s.run(t, nil, "--dry-run")
	t.Log(out)
	if err != nil || !strings.Contains(out, "key        "+key+" (tmpfs) · waited for before signing, deleted right after") || strings.Contains(out, "waiting for") {
		t.Fatalf("--dry-run: %v", err)
	}
	gone(t, dir)
	write(t, key, fakeKey, 0o600)
	out, err = s.run(t, nil, "--dry-run")
	if err != nil || !strings.Contains(out, "there now (a run deletes it on its exit)") {
		t.Fatalf("--dry-run: %v\n%s", err, out)
	}
	there(t, key)
}

// The real minisign 2, where installed, with a throwaway key without
// password made here (so its key ID is checked before signing too).
func TestReleaseRealMinisign(t *testing.T) {
	mpath, err := exec.LookPath("minisign")
	if err != nil {
		t.Skip("no minisign here")
	}
	if v, _ := exec.Command(mpath, "-v").Output(); !strings.HasPrefix(string(v), "minisign 2") {
		t.Skipf("minisign %s is not 2", v)
	}
	s := newSandbox(t)
	kd := t.TempDir()
	gen := exec.Command(mpath, "-G", "-W", "-p", filepath.Join(kd, "k.pub"), "-s", filepath.Join(kd, "k.key"))
	gen.Env = []string{"HOME=" + kd}
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("minisign -G: %v\n%s", err, out)
	}
	pub, err1 := os.ReadFile(filepath.Join(kd, "k.pub"))
	sec, err2 := os.ReadFile(filepath.Join(kd, "k.key"))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	write(t, filepath.Join(s.repo, "internal/upgrade/release.go"),
		"package upgrade\n\nvar releaseKey = \""+strings.Split(string(pub), "\n")[1]+"\"\n", 0o644)
	s.git(t, "commit", "-q", "-am", "test key")
	s.git(t, "tag", "v9.9.9")
	_ = os.Remove(filepath.Join(s.bin, "minisign"))
	if err := os.Symlink(mpath, filepath.Join(s.bin, "minisign")); err != nil {
		t.Fatal(err)
	}
	_, key := s.keyPaths()
	r := s.start(t, nil, "--yes")
	r.waitFor(t, "waiting for the minisign key")
	write(t, key, string(sec), 0o600)
	if err := r.wait(t); err != nil {
		t.Fatalf("release.sh: %v\n%s", err, r.out)
	}
	t.Log(r.out)
	if !strings.Contains(r.out.String(), "Signature and comment signature verified") {
		t.Error("no verification")
	}
	gone(t, key)
}
