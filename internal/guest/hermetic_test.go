package guest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The package's tests are hermetic: they never read nor change the
// machine they run on (a vmchamp machine with features, say), never
// run its package manager, systemctl or user tools, never ask the
// network. TestMain makes that so for all of them:
//   - Root is an empty temp dir (fakeRoot gives a test its own), so
//     AppliedFile, /etc and the rest are never the real ones;
//   - runCmd and queryCmd refuse the system's tools (forbiddenCmds),
//     fetchKey refuses the network, the group seams read under Root;
//     a test fakes what it needs on top (fakeSystem);
//   - PATH starts with shims of forbiddenCmds that fail, for a command
//     run past the seams (a feature script under test, say).
//
// Each refusal is recorded; TestMain fails the run on any, naming it,
// even if the test that did it passed.

// forbiddenCmds are the commands a test must never run for real.
var forbiddenCmds = []string{
	"systemctl", "journalctl", "apt", "apt-get", "apt-key", "dpkg", "dpkg-query",
	"dnf", "dnf5", "yum", "rpm", "pacman", "groupadd", "groupmod", "useradd", "usermod",
}

var (
	guardMu         sync.Mutex
	guardViolations []string
)

// guardViolation records what a test must not have done.
func guardViolation(format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	guardMu.Lock()
	guardViolations = append(guardViolations, msg)
	guardMu.Unlock()
	return errors.New("hermetic test guard: " + msg)
}

func forbidden(argv []string) bool {
	return len(argv) > 0 && slices.Contains(forbiddenCmds, filepath.Base(argv[0]))
}

func TestMain(m *testing.M) {
	os.Exit(runHermetic(m))
}

func runHermetic(m *testing.M) int {
	tmp, err := os.MkdirTemp("", "guest-test.")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(tmp)

	root := filepath.Join(tmp, "root")
	shims := filepath.Join(tmp, "shims")
	violations := filepath.Join(tmp, "violations")
	for _, d := range []string{root, shims} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	for _, c := range forbiddenCmds {
		sh := fmt.Sprintf("#!/bin/sh\necho \"hermetic test guard: real %s run: $*\" >&2\necho \"real %s run: $*\" >>%q\nexit 97\n", c, c, violations)
		if err := os.WriteFile(filepath.Join(shims, c), []byte(sh), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	os.Setenv("PATH", shims+string(os.PathListSeparator)+os.Getenv("PATH"))

	Root = root
	realRun, realQuery := runCmd, queryCmd
	runCmd = func(w io.Writer, env []string, argv ...string) error {
		if forbidden(argv) {
			return guardViolation("runCmd %q (fake it: fakeSystem)", strings.Join(argv, " "))
		}
		return realRun(w, env, argv...)
	}
	queryCmd = func(argv ...string) ([]byte, error) {
		if forbidden(argv) {
			return nil, guardViolation("queryCmd %q (fake it: fakeSystem)", strings.Join(argv, " "))
		}
		return realQuery(argv...)
	}
	fetchKey = func(u string) ([]byte, error) {
		return nil, guardViolation("fetchKey %s (fake it)", u)
	}
	lookupGroup = func(g string) (string, bool) {
		f := groupFields(g)
		if f == nil {
			return "", false
		}
		return f[2], true
	}
	inGroup = func(name, gid string) (bool, error) {
		if !hasUser(name) {
			return false, fmt.Errorf("user: unknown user %s", name)
		}
		if gid == "" {
			return false, nil
		}
		for l := range strings.SplitSeq(readRoot("/etc/group"), "\n") {
			if f := strings.Split(l, ":"); len(f) == 4 && f[2] == gid {
				return slices.Contains(strings.Split(f[3], ","), name), nil
			}
		}
		return false, nil
	}

	code := m.Run()

	if b, err := os.ReadFile(violations); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			guardViolation("%s", sc.Text())
		}
	}
	if len(guardViolations) > 0 {
		fmt.Fprintln(os.Stderr, "FAIL: hermetic test guard: tests touched the real system:")
		for _, v := range guardViolations {
			fmt.Fprintln(os.Stderr, "  "+v)
		}
		return 1
	}
	return code
}

// readRoot is file p under Root, "" if there is none.
func readRoot(p string) string {
	b, _ := os.ReadFile(path(p))
	return string(b)
}

// groupFields are /etc/group's fields for g under Root, nil if none.
func groupFields(g string) []string {
	for l := range strings.SplitSeq(readRoot("/etc/group"), "\n") {
		if f := strings.Split(l, ":"); len(f) == 4 && f[0] == g {
			return f
		}
	}
	return nil
}

// hasUser says whether /etc/passwd under Root has name.
func hasUser(name string) bool {
	for l := range strings.SplitSeq(readRoot("/etc/passwd"), "\n") {
		if n, _, _ := strings.Cut(l, ":"); n == name && n != "" {
			return true
		}
	}
	return false
}

// The guard refuses the system's tools through the seams and on PATH.
func TestHermeticGuard(t *testing.T) {
	saved := guardViolations
	t.Cleanup(func() {
		guardMu.Lock()
		guardViolations = saved
		guardMu.Unlock()
	})
	if err := runCmd(io.Discard, nil, "systemctl", "enable", "--now", "docker"); err == nil || !strings.Contains(err.Error(), "hermetic test guard") {
		t.Errorf("runCmd systemctl: %v", err)
	}
	if _, err := queryCmd("/usr/bin/dpkg-query", "-W"); err == nil || !strings.Contains(err.Error(), "hermetic test guard") {
		t.Errorf("queryCmd dpkg-query: %v", err)
	}
	if _, err := fetchKey("https://example.com/key"); err == nil {
		t.Error("fetchKey reached the network")
	}
	if Root == "/" {
		t.Error("Root is the real root")
	}
	if _, ok := lookupGroup("root"); ok {
		t.Error("lookupGroup read the real /etc/group")
	}
	guardMu.Lock()
	n := len(guardViolations) - len(saved)
	guardMu.Unlock()
	if n != 3 {
		t.Errorf("%d violations recorded, want 3", n)
	}
}
