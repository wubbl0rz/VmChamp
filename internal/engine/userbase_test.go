package engine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Tests never touch the real /run/user/<uid>/vmchamp: they set
// TestUserRunEnv or $XDG_RUNTIME_DIR to their own dir (or a missing one:
// the os.TempDir fallback); userBase's own tests set userRunDir and
// portsTmp. The session's own $XDG_RUNTIME_DIR, which go test hands on,
// is never taken.
func init() {
	userRunDir = testUserRunDir
	portsTmp = os.TempDir()
}

func testUserRunDir() string {
	if d := os.Getenv(TestUserRunEnv); d != "" {
		return d
	}
	if x := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(x) && filepath.Clean(x) != "/run/user/"+strconv.Itoa(os.Getuid()) {
		return x
	}
	return filepath.Join(os.TempDir(), "no-user-run-dir")
}

// go test ./... of 2026-12-15 wrote /run/user/<uid>/vmchamp/auth (and took
// a claude-token there): the AuthDir tests set TestUserRunEnv, which this
// package's tests did not read, and the session's $XDG_RUNTIME_DIR won.
func TestTestsKeepOutOfUserRunDir(t *testing.T) {
	real := "/run/user/" + strconv.Itoa(os.Getuid())
	t.Setenv(TestUserRunEnv, "")
	t.Setenv("XDG_RUNTIME_DIR", real)
	if got := userRunDir(); got == real {
		t.Errorf("the session's runtime dir %s is the tests'", got)
	}
	own := t.TempDir()
	t.Setenv(TestUserRunEnv, own)
	if got := userRunDir(); got != own {
		t.Errorf("with %s=%s: %s", TestUserRunEnv, own, got)
	}
	if dir, err := AuthDir(); err != nil || !strings.HasPrefix(dir, own+"/") {
		t.Errorf("AuthDir %s, %v: not in %s", dir, err, own)
	}
}

// VF-2: a container's netd is found whatever $XDG_RUNTIME_DIR says: one
// started from another session setup is not "down" (status warned so),
// and a start does not start a second one beside it.
func TestContainerRunDirStable(t *testing.T) {
	run := shortRun(t, t.TempDir())
	defer func(f func() string) { userRunDir = f }(userRunDir)
	userRunDir = func() string { return run }

	t.Setenv("XDG_RUNTIME_DIR", shortRun(t, t.TempDir()))
	p := bannerSSHD(t, false)
	fakeNetd(t, "docker:x", "vmchamp-p", p)
	dir, err := containerRunDir("docker:x", "vmchamp-p")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != filepath.Join(run, "vmchamp") {
		t.Errorf("runtime dir %s, not in the user's %s", dir, filepath.Join(run, "vmchamp"))
	}

	// Another session: another runtime dir, and another TMPDIR.
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	netdLabels := map[string]string{SettingLabel("network"): NetInternet}
	m := Machine{Name: "vmchamp-p", State: "running", Labels: netdLabels, Backend: BackendContainer}
	netdPorts(&m, "docker:x")
	if m.NetdDown || m.SSHPort() != p {
		t.Errorf("from another runtime dir: NetdDown %v, port %d, want %d", m.NetdDown, m.SSHPort(), p)
	}
	if port, ok := containerNetdPort("docker:x", "vmchamp-p"); !ok || port != p {
		t.Errorf("containerNetdPort: %d %v", port, ok)
	}

	// Without logind's dir: /tmp's, also whatever TMPDIR says.
	tmp := t.TempDir()
	defer func(s string) { portsTmp = s }(portsTmp)
	userRunDir, portsTmp = func() string { return filepath.Join(run, "none") }, tmp
	base, _ := containerRunPath("docker:x", "vmchamp-p")
	if want := filepath.Join(tmp, "vmchamp-"+strconv.Itoa(os.Getuid())); base != want {
		t.Errorf("fallback %s, want %s", base, want)
	}
}
