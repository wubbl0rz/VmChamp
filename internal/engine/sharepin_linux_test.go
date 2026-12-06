package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// testVirtiofsd is a real virtiofsd for the pinned share's test:
// $VMCHAMP_TEST_VIRTIOFSD, else the embedded one's (a build with the
// vmassets tag); "" none.
func testVirtiofsd() string {
	if p := os.Getenv("VMCHAMP_TEST_VIRTIOFSD"); p != "" {
		return p
	}
	return vmToolsNow().virtiofsd
}

// A pinned share (a machine's /work): virtiofsd serves the dir that was
// opened without following a link, checked by its sandbox's root.
func TestStartVirtiofsdPinned(t *testing.T) {
	bin := testVirtiofsd()
	if bin == "" {
		t.Skip("no virtiofsd (VMCHAMP_TEST_VIRTIOFSD)")
	}
	t.Setenv("VMCHAMP_VIRTIOFSD", bin)
	t.Setenv("VMCHAMP_QEMU", "/bin/true")
	run := shortDir(t)
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	proj := filepath.Join(tmp, "src", "proj")
	os.MkdirAll(proj, 0o755)
	sh := VMShare{Tag: "vol0", Dir: proj, Pin: true}
	if err := startVirtiofsd(context.Background(), run, sh, filepath.Join(run, "fs.sock")); err != nil {
		t.Fatalf("real dir: %v", err)
	}
	killHelpers(run, "virtiofsd")

	// A part swapped for a link since the machine was made: refused
	// before virtiofsd starts.
	os.Rename(filepath.Join(tmp, "src"), filepath.Join(tmp, "src.old"))
	os.MkdirAll(filepath.Join(tmp, "secret", "proj"), 0o755)
	os.Symlink(filepath.Join(tmp, "secret"), filepath.Join(tmp, "src"))
	err := startVirtiofsd(context.Background(), run, sh, filepath.Join(run, "fs.sock"))
	if err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("swapped: %v", err)
	}
}

// A virtiofsd whose sandbox is not in the dir checked (it opened
// something else: swapped between check and mount) is refused, and
// ended.
func TestStartVirtiofsdPinOther(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 for the fake virtiofsd")
	}
	fake := filepath.Join(t.TempDir(), "virtiofsd")
	// Listens on --socket-path, never enters a sandbox.
	script := "#!" + py + "\nimport socket, sys, time\n" +
		"p = [a.split('=', 1)[1] for a in sys.argv if a.startswith('--socket-path=')][0]\n" +
		"s = socket.socket(socket.AF_UNIX); s.bind(p); s.listen(1); time.sleep(60)\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMCHAMP_VIRTIOFSD", fake)
	t.Setenv("VMCHAMP_QEMU", "/bin/true")
	old := pinWait
	pinWait = 300 * time.Millisecond
	defer func() { pinWait = old }()
	run := shortDir(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	err = startVirtiofsd(context.Background(), run, VMShare{Tag: "vol0", Dir: dir, Pin: true}, filepath.Join(run, "fs.sock"))
	if err == nil || !strings.Contains(err.Error(), "does not serve the directory checked") {
		t.Fatalf("got %v", err)
	}
	// Unpinned (the guest binary's share): not checked.
	err = startVirtiofsd(context.Background(), run, VMShare{Tag: "vol1", Dir: dir}, filepath.Join(run, "fs1.sock"))
	// The fake is no virtiofsd to killHelpers: by its pidfile.
	if b, rerr := os.ReadFile(filepath.Join(run, "virtiofsd-vol1.pid")); rerr == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	if err != nil {
		t.Fatalf("unpinned: %v", err)
	}
}

// shortDir is a temp dir short enough for unix sockets.
func shortDir(t *testing.T) string {
	d, err := os.MkdirTemp("", "vp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}
