//go:build vmlive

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

// TestMounts: the setting mounts on each backend (Debian). A read-only
// mount is visible and live, and root in the machine cannot write it,
// not even after a remount; a rw one is written both ways. --rw warns
// and needs --yes without a terminal; a refused dir (~/.ssh) is refused.
// A symlink the machine made on the way to a mount in its home stops
// the start. rm takes a mount off at the next start (a vm in place, a
// container replaced).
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
	// In the (test's) home: lands in the machine's home, through a dir
	// on the way (mt-NAME). Outside: under /vmchamp/host.
	hostRO := filepath.Join(live.home, "mt-"+m.name, "ro")
	hostRW := filepath.Join(live.home, "mt-"+m.name, "rw")
	hostSrv := filepath.Join(live.root, "srv-"+m.name)
	for _, dir := range []string{hostRO, hostRW, hostSrv, filepath.Join(live.home, ".ssh")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(hostRO, "hello"), []byte("from the host\n"), 0o644)
	os.WriteFile(filepath.Join(hostSrv, "srv"), []byte("srv file\n"), 0o644)

	out := m.must(t, cmdTimeout, "mounts", "add", hostRO, hostSrv)
	if !hasWords(out, "~/mt-"+m.name+"/ro", "read-only") {
		t.Errorf("mounts add:\n%s", indent(out))
	}
	out, err := m.run(t, cmdTimeout, "mounts", "add", "--rw", hostRW)
	wantRefused(t, "mounts add --rw without a terminal", out, err, "--yes")
	if !hasWords(out, "the machine may change every file") {
		t.Errorf("mounts add --rw: no warning\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "mounts", "add", "--rw", "--yes", hostRW)
	out, err = m.run(t, cmdTimeout, "mounts", "add", filepath.Join(live.home, ".ssh"))
	wantRefused(t, "mounts add ~/.ssh", out, err, "refused", "ssh")

	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: started with mounts in %v", b, time.Since(t0).Round(100*time.Millisecond))

	vmHome := "/home/" + strings.TrimSpace(m.sh(t, "id -un"))
	ro := vmHome + "/mt-" + m.name + "/ro"
	rw := vmHome + "/mt-" + m.name + "/rw"
	srv := "/vmchamp/host" + hostSrv
	root := func(cmd string) string {
		out, err := sshAs(t, m, m.rootAlias(), cmd)
		if err != nil && !strings.Contains(out, "exit=") {
			t.Errorf("as root %q: %v\n%s", cmd, err, indent(out))
		}
		return out
	}
	if got := m.sh(t, "cat "+ro+"/hello "+srv+"/srv"); !strings.Contains(got, "from the host") || !strings.Contains(got, "srv file") {
		t.Errorf("reading the mounts:\n%s", indent(got))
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
	// rw: the machine writes, the host sees it.
	m.sh(t, "echo from-the-machine > "+rw+"/m")
	if b, err := os.ReadFile(filepath.Join(hostRW, "m")); err != nil || !strings.Contains(string(b), "from-the-machine") {
		t.Errorf("rw: the host does not see the machine's file: %v %q", err, b)
	}
	if got := m.sh(t, "vmchamp-info"); !hasWords(got, ro+" · read-only", srv+" · read-only") || strings.Contains(got, hostRO) {
		t.Errorf("vmchamp-info:\n%s", indent(got))
	}
	if out := m.must(t, cmdTimeout, "status"); !hasWords(out, "mounts", "rw") {
		t.Errorf("status:\n%s", indent(out))
	}

	// The machine makes the way to a mount in its home a symlink: the
	// next start refuses it.
	m.must(t, cmdTimeout, "stop")
	home := filepath.Join(live.data, "vmchamp", "home", m.key)
	way := filepath.Join(home, "mt-"+m.name)
	if _, err := os.Lstat(way); err != nil {
		t.Fatalf("the way to the mounts in the machine's home on the host: %v", err)
	}
	if err := os.RemoveAll(way); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", way); err != nil {
		t.Fatal(err)
	}
	out, err = m.run(t, startTimeout, "start", "--detach")
	wantRefused(t, "a symlink on the way to a mount", out, err, "symlink")
	os.Remove(way)

	// rm: the next start takes it off (vm in place, a container anew).
	m.must(t, cmdTimeout, "mounts", "rm", hostSrv)
	args := []string{"start", "--detach"}
	if b != "vm" {
		args = append(args, "--yes")
	}
	m.must(t, startTimeout, args...)
	if got := m.sh(t, "test -e "+srv+"/srv && echo still || echo gone; cat "+ro+"/hello"); !strings.Contains(got, "gone") || !strings.Contains(got, "from the host") {
		t.Errorf("after mounts rm:\n%s", indent(got))
	}
}
