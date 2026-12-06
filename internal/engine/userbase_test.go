package engine

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The tests never touch the user's real /run/user/<uid>/vmchamp
// (userBase): logind's dir of the user is $XDG_RUNTIME_DIR, which the
// tests set to a dir of their own (or a dir not there: then the /tmp
// fallback, os.TempDir in tests). Tests of userBase itself set
// userRunDir and portsTmp.
func init() {
	userRunDir = func() string {
		if x := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(x) {
			return x
		}
		return filepath.Join(os.TempDir(), "no-user-run-dir")
	}
	portsTmp = os.TempDir()
}

// VF-2: a container's netd is found whatever $XDG_RUNTIME_DIR says: one
// started from another session setup is not "down" (status warned so),
// and a start does not start a second one beside it.
func TestContainerRunDirStable(t *testing.T) {
	run := t.TempDir()
	defer func(f func() string) { userRunDir = f }(userRunDir)
	userRunDir = func() string { return run }

	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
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
	m := Machine{Name: "vmchamp-p", State: "running", Labels: netdLabels, Backend: BackendDocker}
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

// shortRunDir is a runtime dir for a test, short: a socket path in it has
// a limit of about 100 bytes, which t.TempDir's long names may pass.
func shortRunDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
