//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestMounts: the setting mounts on each backend (Debian). Every mount
// lands under /vmchamp/host at its host path. A read-only mount is
// visible and live, and root in the machine cannot write it, not even
// after a remount; a rw one in it is written both ways. --rw and a dir
// with keys (~/.ssh, here through a symlink) warn and need --yes without
// a terminal; the link is warned of at start too. A file and the same
// mode twice are refused. rm takes a mount off at the next start (a vm
// in place, a container replaced). A mount through a symlink that was
// re-pointed since it was added is refused at start (audit MNT-1).
func TestMounts(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			t.Parallel()
			mountsStory(t, b, plan.Debian)
		})
	}
}

func mountsStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "mt"})
	// In the (test's) home a read-only dir with a rw one in it; one
	// outside the home; a link to ~/.ssh.
	hostRO := filepath.Join(live.home, "mt-"+m.name)
	hostRW := filepath.Join(hostRO, "rw")
	hostSrv := filepath.Join(live.root, "srv-"+m.name)
	ssh := filepath.Join(live.home, ".ssh")
	for _, dir := range []string{hostRW, hostSrv, ssh} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(hostRO, "hello"), []byte("from the host\n"), 0o644)
	os.WriteFile(filepath.Join(hostSrv, "srv"), []byte("srv file\n"), 0o644)
	link := filepath.Join(live.home, "keys-"+m.name)
	if err := os.Symlink(ssh, link); err != nil {
		t.Fatal(err)
	}

	out := m.must(t, cmdTimeout, "mounts", "add", hostRO, hostSrv)
	if !hasWords(out, "~/mt-"+m.name, "read-only") {
		t.Errorf("mounts add:\n%s", indent(out))
	}
	out, err := m.run(t, cmdTimeout, "mounts", "add", filepath.Join(hostRW))
	wantRefused(t, "the same mode in a mount", out, err, "already")
	out, err = m.run(t, cmdTimeout, "mounts", "add", filepath.Join(hostRO, "hello"))
	wantRefused(t, "a file", out, err, "only directories", "mounts add ~/mt-"+m.name)
	out, err = m.run(t, cmdTimeout, "mounts", "add", "--rw", hostRW)
	wantRefused(t, "mounts add --rw without a terminal", out, err, "--yes")
	if !hasTag(out, "warning") || !hasWords(out, "rw") {
		t.Errorf("mounts add --rw: no warning\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "mounts", "add", "--rw", "--yes", hostRW)
	out, err = m.run(t, cmdTimeout, "mounts", "add", link)
	wantRefused(t, "mounts add a link to ~/.ssh without a terminal", out, err, "--yes")
	if !hasTag(out, "warning") || !hasWords(out, "~/.ssh") {
		t.Errorf("mounts add a link to ~/.ssh: no warning\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "mounts", "add", "--yes", link)

	t0 := time.Now()
	out = m.start(t, buildTimeout)
	t.Logf("%s: started with mounts in %v", b, time.Since(t0).Round(100*time.Millisecond))
	if !hasTag(out, "warning") || !hasWords(out, "keys-"+m.name, "~/.ssh") {
		t.Errorf("start: no warning of the link to ~/.ssh\n%s", indent(out))
	}

	ro := "/vmchamp/host" + hostRO
	rw := "/vmchamp/host" + hostRW
	srv := "/vmchamp/host" + hostSrv
	root := func(cmd string) string {
		out, err := sshAs(t, m, m.rootAlias(), cmd)
		if err != nil && !strings.Contains(out, "exit=") {
			t.Errorf("as root %q: %v\n%s", cmd, err, indent(out))
		}
		return out
	}
	if got := m.sh(t, "cat "+ro+"/hello "+srv+"/srv; test -d /vmchamp/host"+link+" && echo has-keys"); !hasWords(got, "from the host", "srv file", "has-keys") {
		t.Errorf("reading the mounts:\n%s", indent(got))
	}
	if got := m.sh(t, "ls ~"); strings.Contains(got, "mt-") {
		t.Errorf("a mount in the machine's home:\n%s", indent(got))
	}
	// Root cannot write a read-only one, not after a remount either.
	for _, dir := range []string{ro, srv} {
		got := root("touch " + dir + "/by-root 2>&1; echo exit=$?; mount -o remount,rw " + dir + " 2>&1; touch " + dir + "/by-root2 2>&1; echo exit=$?")
		if strings.Count(got, "exit=1") != 2 {
			t.Errorf("root wrote in the read-only %s:\n%s", dir, indent(got))
		}
	}
	for _, f := range []string{filepath.Join(hostRO, "by-root"), filepath.Join(hostRO, "by-root2"), filepath.Join(hostSrv, "by-root"), filepath.Join(hostSrv, "by-root2")} {
		if _, err := os.Lstat(f); err == nil {
			t.Errorf("%s made on the host by root in the machine", f)
		}
	}
	// Live: a change on the host shows at once.
	os.WriteFile(filepath.Join(hostRO, "later"), []byte("later\n"), 0o644)
	if got := m.sh(t, "cat "+ro+"/later"); !strings.Contains(got, "later") {
		t.Errorf("a host change does not show:\n%s", indent(got))
	}
	// rw in the read-only one: the machine writes, the host sees it.
	m.sh(t, "echo from-the-machine > "+rw+"/m")
	if b, err := os.ReadFile(filepath.Join(hostRW, "m")); err != nil || !strings.Contains(string(b), "from-the-machine") {
		t.Errorf("rw: the host does not see the machine's file: %v %q", err, b)
	}
	if got := m.sh(t, "vmchamp-info"); !hasWords(got, ro+" · read-only", srv+" · read-only") {
		t.Errorf("vmchamp-info:\n%s", indent(got))
	}
	if out := m.must(t, cmdTimeout, "status"); !hasWords(out, "mounts", "rw") {
		t.Errorf("status:\n%s", indent(out))
	}

	// rm: the next start takes them off (vm in place, a container anew).
	m.must(t, cmdTimeout, "stop")
	m.must(t, cmdTimeout, "mounts", "rm", hostSrv, link)
	args := []string{"start", "--detach"}
	if b != "vm" {
		args = append(args, "--yes")
	}
	m.must(t, startTimeout, args...)
	if got := m.sh(t, "test -e "+srv+"/srv && echo still || echo gone; cat "+ro+"/hello"); !strings.Contains(got, "gone") || !strings.Contains(got, "from the host") {
		t.Errorf("after mounts rm:\n%s", indent(got))
	}

	// A mount through a symlink keeps the real path it had when added:
	// the link re-pointed, start refuses (audit MNT-1); put back, it
	// starts again.
	dirA := filepath.Join(live.root, "pinA-"+m.name)
	dirB := filepath.Join(live.root, "pinB-"+m.name)
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dirA, "a"), []byte("pin-dir-a\n"), 0o644)
	os.WriteFile(filepath.Join(dirB, "b"), []byte("pin-dir-b\n"), 0o644)
	pin := filepath.Join(live.root, "pin-"+m.name)
	if err := os.Symlink(dirA, pin); err != nil {
		t.Fatal(err)
	}
	repoint := func(to string) {
		t.Helper()
		if err := os.Remove(pin); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, pin); err != nil {
			t.Fatal(err)
		}
	}
	mnt := "/vmchamp/host" + pin
	m.must(t, cmdTimeout, "stop")
	m.must(t, cmdTimeout, "mounts", "add", pin)
	m.must(t, startTimeout, args...)
	if got := m.sh(t, "cat "+mnt+"/a"); !strings.Contains(got, "pin-dir-a") {
		t.Errorf("the mount through a link:\n%s", indent(got))
	}
	m.must(t, cmdTimeout, "stop")
	repoint(dirB)
	out, err = m.run(t, startTimeout, args...)
	wantRefused(t, "start with a re-pointed mount (MNT-1)", out, err, "mounts rm")
	repoint(dirA)
	m.must(t, startTimeout, args...)
	if got := m.sh(t, "cat "+mnt+"/a; ls "+mnt); !strings.Contains(got, "pin-dir-a") || strings.Contains(got, "pin-dir-b") || hasWords(got, "b") {
		t.Errorf("the link put back:\n%s", indent(got))
	}
}
