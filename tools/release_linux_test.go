package tools

// Tests of tools/release.sh's questions and its tools download. Each run
// is in a git repository of its own in a temp folder, with release.sh
// copied in and stubs for the scripts it calls, and a PATH of links to
// the few real programs it needs and fakes: no real minisign, go or
// curl is reachable, so nothing can be signed, downloaded or tagged
// outside that folder.

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The real programs release.sh and its stubs use (fakes replace go,
// minisign and curl).
var realTools = []string{
	"sh", "git", "xz", "tar", "gzip", "sha256sum", "sed", "awk", "grep", "cut", "od",
	"base64", "tr", "wc", "df", "mkdir", "rm", "mv", "chmod", "cat", "dirname",
	"head", "tail", "uname", "du", "env", "date", "ls", "sort",
}

type sandbox struct {
	repo, bin string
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
	s := &sandbox{repo: filepath.Join(d, "repo"), bin: filepath.Join(d, "bin")}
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
	write(t, filepath.Join(r, "tools/changelog.sh"), "#!/bin/sh\ncase $1 in count) echo 1 ;; release) echo 'test guard: past go on' >&2; exit 1 ;; esac\n", 0o755)
	write(t, filepath.Join(r, "tools/vmassets.sh"), "#!/bin/sh\necho 'cache stub bundle'\n", 0o755)
	write(t, filepath.Join(r, "tools/sources.sh"), "#!/bin/sh\necho 'stub sources'\n", 0o755)
	write(t, filepath.Join(r, ".gitignore"), "build/\n", 0o644)
	// An SLH-DSA secret key as far as the preflight reads it: "SL",
	// encrypted ("Sc"), so its key ID is not compared.
	write(t, filepath.Join(d, "home/.minisign/minisign2.key"), "untrusted comment: test\nU0xTYzAwMDAwMDAwMDAwMDAwMDA=\n", 0o600)
	// go: the version go.mod wants, unless FAKE_GO names another.
	want := ""
	for _, l := range strings.Split(string(gomod), "\n") {
		if v, ok := strings.CutPrefix(l, "toolchain "); ok {
			want = v
		} else if v, ok := strings.CutPrefix(l, "go "); ok && want == "" {
			want = "go" + v
		}
	}
	s.fake("go", "#!/bin/sh\n[ \"$*\" = 'env GOVERSION' ] && echo \"${FAKE_GO:-"+want+"}\"\n")
	s.fake("minisign", "#!/bin/sh\ncase $1 in -v) echo \"minisign ${FAKE_MINISIGN:-2.0.1}\" ;; *) echo 'fake minisign: no signing in tests' >&2; exit 1 ;; esac\n")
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
		"PATH=" + s.bin, "HOME=" + home, "LC_ALL=C",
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
