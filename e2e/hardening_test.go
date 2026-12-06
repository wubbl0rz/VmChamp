//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// TestContainerHardening is what a container machine (Debian, sudo on,
// no features) keeps from what runs in it, on Docker and on Podman, each
// shown with a harmless probe:
//
//   - kernel keyrings: keyctl(KEYCTL_GET_KEYRING_ID) is ENOSYS for the
//     user and root (the host's keyrings are not the machine's);
//   - user namespaces: unshare -U fails for the user and root,
//     vmchamp-info and status say userns no;
//   - /work and the home are nosuid,nodev: a setuid-root copy of id that
//     root leaves in /work runs as the user; root cannot mknod (no
//     MKNOD in the bounding set);
//   - limits: pids.max 16384, memory.max the host's but what it keeps,
//     /tmp at most a quarter of that;
//   - the cgroup root and its files are root's, not writable by the
//     user (rootless Podman's keep-id gave them to the user);
//   - status warns that root in the machine is root on /work on a
//     rootful engine, and says (--verbose) that machines on Docker run
//     without AppArmor where the host has it.
func TestContainerHardening(t *testing.T) {
	for _, b := range []string{"docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			hardeningStory(t, b, plan.Debian)
		})
	}
}

func hardeningStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "hard"})
	installProbe(t, m)
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: started in %v", b, time.Since(t0).Round(time.Second))
	checkBooted(t, m)
	security, _ := engineCmd(b, 30*time.Second, "info", "--format", "{{json .SecurityOptions}}")
	rootless := strings.Contains(security, "rootless")

	t.Run("keyrings", func(t *testing.T) {
		if out, ok := probe(t, m, "keyring"); ok || !strings.Contains(out, "function not implemented") {
			t.Errorf("the user's keyring: %s", out)
		}
		if out, err := sshAs(t, m, m.name+".root", "/work/probe keyring"); err == nil || !strings.Contains(out, "function not implemented") {
			t.Errorf("root's keyring: %v %s", err, out)
		}
	})

	t.Run("userns", func(t *testing.T) {
		for _, who := range []string{"", "sudo "} {
			out := m.sh(t, who+"unshare -U true 2>&1; echo exit=$?; "+who+"unshare -Urn true 2>&1; echo exit=$?")
			if strings.Count(out, "exit=1") != 2 || !strings.Contains(out, "Operation not permitted") {
				t.Errorf("%sunshare -U:\n%s", who, indent(out))
			}
		}
		// Threads, fork and the rest of clone work (the machine booted,
		// ssh runs); a mount namespace fails for want of the capability.
		if got := m.sh(t, "vmchamp-info | grep -E '^ *userns '"); !strings.Contains(got, "userns      no") {
			t.Errorf("vmchamp-info: %q", got)
		}
		if out := m.must(t, cmdTimeout, "status"); !strings.Contains(out, "userns") || !strings.Contains(out, "unshare -U refused") {
			t.Errorf("status:\n%s", indent(out))
		}
	})

	t.Run("nosuid-nodev", func(t *testing.T) {
		home := "/home/" + strings.TrimSpace(m.sh(t, "id -un"))
		for _, dir := range []string{"/work", home} {
			opts := strings.TrimSpace(m.sh(t, "findmnt -no OPTIONS "+dir))
			if f := strings.Split(opts, ","); !slices.Contains(f, "nosuid") || !slices.Contains(f, "nodev") || !slices.Contains(f, "rw") {
				t.Errorf("%s: %s", dir, opts)
			}
		}
		// What root of an earlier machine (or this one) leaves in /work:
		// a setuid-root id raises nothing in the machine.
		out := m.sh(t, "sudo install -m 4755 -o root /usr/bin/id /work/suid-id && /work/suid-id -u; ls -ln /work/suid-id | cut -d' ' -f1,3")
		if f := strings.Fields(out); len(f) != 3 || f[0] != "1000" || f[1] != "-rwsr-xr-x" {
			t.Errorf("setuid id in /work: %q", out)
		}
		// On the host it is a setuid file all the same (nosuid holds only
		// in machines): root's on a rootful engine, a subordinate id's on
		// rootless Podman. Documented; status warns on a rootful one.
		if fi, err := os.Stat(filepath.Join(m.dir, "suid-id")); err == nil {
			st := fi.Sys().(*syscall.Stat_t)
			t.Logf("on the host: %v uid %d", fi.Mode(), st.Uid)
		}
		m.sh(t, "sudo rm -f /work/suid-id")
		out = m.sh(t, "sudo mknod /work/null c 1 3 2>&1; echo exit=$?; ls /work/null 2>&1; grep CapBnd /proc/self/status")
		if !strings.Contains(out, "exit=1") || !strings.Contains(out, "No such file") {
			t.Errorf("mknod as root:\n%s", indent(out))
		}
		if bnd := firstLineWith(out, "CapBnd:"); bnd == "" || capBit(strings.Fields(bnd)[1], 27) {
			t.Errorf("MKNOD in the bounding set: %q", bnd)
		}
	})

	t.Run("limits", func(t *testing.T) {
		out := m.sh(t, "cat /sys/fs/cgroup/pids.max /sys/fs/cgroup/memory.max; df -B1 --output=size /tmp | tail -1")
		f := strings.Fields(out)
		if len(f) != 3 || f[0] != "16384" {
			t.Fatalf("pids.max, memory.max, /tmp: %q", out)
		}
		mem, err1 := strconv.ParseInt(f[1], 10, 64)
		tmp, err2 := strconv.ParseInt(f[2], 10, 64)
		total := hostMemBytes(t, b)
		want := total - min(2<<30, total/4)
		if err1 != nil || err2 != nil || mem > want || mem < want-(16<<20) {
			t.Errorf("memory.max %s, want about %d (host %d)", f[1], want, total)
		}
		if tmp > mem/4+(1<<20) {
			t.Errorf("/tmp is %d bytes, more than a quarter of memory.max %d", tmp, mem)
		}
		t.Logf("pids.max %s, memory.max %s, /tmp %s", f[0], f[1], f[2])
	})

	t.Run("cgroup-root", func(t *testing.T) {
		out := m.sh(t, "stat -c '%u %A' /sys/fs/cgroup /sys/fs/cgroup/cgroup.procs /sys/fs/cgroup/cgroup.kill; "+
			"test -w /sys/fs/cgroup/cgroup.procs && echo PROCS-WRITABLE; test -w /sys/fs/cgroup/cgroup.freeze && echo FREEZE-WRITABLE; "+
			"mkdir /sys/fs/cgroup/x 2>/dev/null && echo MKDIR-OK; echo $$ > /sys/fs/cgroup/cgroup.procs 2>/dev/null && echo MOVED; true")
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] != "0" {
				t.Errorf("not root's: %s", l)
			}
		}
		for _, bad := range []string{"PROCS-WRITABLE", "FREEZE-WRITABLE", "MKDIR-OK", "MOVED"} {
			if strings.Contains(out, bad) {
				t.Errorf("the user: %s\n%s", bad, indent(out))
			}
		}
		// systemd still manages it: the user's manager runs.
		if got := m.sh(t, "systemctl --user is-system-running 2>&1 || true"); !strings.Contains(got, "running") && !strings.Contains(got, "degraded") {
			t.Errorf("systemctl --user: %q", got)
		}
	})

	t.Run("status-notes", func(t *testing.T) {
		out := m.must(t, cmdTimeout, "status", "--verbose")
		if got := strings.Contains(out, "rootful engine: root in a container machine is root on /work"); got == rootless {
			t.Errorf("rootless %v, rootful warning %v:\n%s", rootless, got, indent(out))
		}
		// VF-4: the label says it, the text not again.
		if strings.Contains(out, "(rootful engine)") {
			t.Errorf("rootful engine said twice:\n%s", indent(out))
		}
		apparmor := b == "docker" && strings.Contains(security, "apparmor")
		if got := strings.Contains(out, "machines on Docker run without AppArmor"); got != apparmor {
			t.Errorf("AppArmor on the host %v, said %v:\n%s", apparmor, got, indent(out))
		}
	})
	t.Run("user-limits", func(t *testing.T) { userLimitsCheck(t, m, rootless) })

	t.Run("info-paths", func(t *testing.T) {
		// VV-5: vmchamp-info and what it reads name the mounts by their
		// paths in the machine, not the host's.
		out := m.sh(t, "vmchamp-info; vmchamp-info --json; cat /etc/vmchamp/machine")
		for _, host := range []string{m.dir, m.homeDir(), live.root} {
			if strings.Contains(out, host) {
				t.Errorf("host path %s in:\n%s", host, indent(out))
			}
		}
		if !strings.Contains(out, "mount=/work\n") {
			t.Errorf("no mount=/work:\n%s", indent(out))
		}
	})

	t.Run("restart", func(t *testing.T) {
		// Limits as on a smaller host when the machine was made: the
		// next start sets them after this host (more RAM, another host).
		if out, err := engineCmd(b, 30*time.Second, "update", "--memory", "1g", "--memory-swap", "2g", "--pids-limit", "100", m.vmName()); err != nil {
			t.Fatalf("docker update: %v %s", err, out)
		}
		m.must(t, cmdTimeout, "stop")
		// VF-1: a stopped machine on Podman did not start again ("volume
		// <id>: want an absolute, clean path").
		m.start(t, startTimeout)
		checkBooted(t, m)
		out := m.sh(t, "cat /sys/fs/cgroup/pids.max /sys/fs/cgroup/memory.max")
		total := hostMemBytes(t, b)
		want := total - min(2<<30, total/4)
		f := strings.Fields(out)
		mem, _ := strconv.ParseInt(f[len(f)-1], 10, 64)
		if len(f) != 2 || f[0] != "16384" || mem > want || mem < want-(16<<20) {
			t.Errorf("after the start: pids.max, memory.max %q, want 16384 and about %d", out, want)
		}
		swap, _ := engineCmd(b, 30*time.Second, "inspect", "--format", "{{.HostConfig.Memory}} {{.HostConfig.MemorySwap}}", m.vmName())
		if g := strings.Fields(swap); len(g) != 2 || g[1] != strconv.FormatInt(2*mem, 10) {
			t.Errorf("memory, memory+swap after the start: %q", swap)
		}
		if st := m.must(t, cmdTimeout, "status"); !strings.Contains(st, " of "+bytesText(mem)) {
			t.Logf("status (memory of %s):\n%s", bytesText(mem), indent(st))
		}
		userLimitsCheck(t, m, rootless)
	})
	rmAndCheck(t, m)
}

// userLimitsCheck (LC-2): on rootless Podman the machine's per-user
// limits (its user namespace's /proc/sys/user) are half the host's,
// whose user its charges count against too, and neither the user nor
// root (sudo) can raise them; on a rootful engine the machine user is
// the host user (documented), the values are the host's.
func userLimitsCheck(t *testing.T, m *machine, rootless bool) {
	names := []string{"max_inotify_instances", "max_inotify_watches", "max_user_namespaces"}
	var paths []string
	for _, n := range names {
		paths = append(paths, "/proc/sys/user/"+n)
	}
	got := strings.Fields(m.sh(t, "cat "+strings.Join(paths, " ")))
	if len(got) != len(names) {
		t.Fatalf("in the machine: %q", got)
	}
	for i, n := range names {
		b, err := os.ReadFile(paths[i])
		if err != nil {
			t.Fatal(err)
		}
		host, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		in, _ := strconv.ParseInt(got[i], 10, 64)
		t.Logf("%s: host %d, machine %d", n, host, in)
		if rootless && (in >= host || in != host/2) {
			t.Errorf("%s in the machine %d, want half the host's %d", n, in, host)
		}
	}
	if !rootless {
		return
	}
	for _, who := range []string{"", "sudo "} {
		out := m.sh(t, who+"sh -c 'echo 1000000 > /proc/sys/user/max_inotify_instances' 2>&1; echo exit=$?; cat /proc/sys/user/max_inotify_instances")
		if !strings.Contains(out, "exit=1") && !strings.Contains(out, "exit=2") || strings.Contains(out, "1000000") {
			t.Errorf("%sraising max_inotify_instances:\n%s", who, indent(out))
		}
	}
}

// bytesText is n as ui.Bytes shows it, for status's memory.
func bytesText(n int64) string { return ui.Bytes(n) }

// capBit tells whether the capability bit n is set in hexCaps (as in
// /proc/<pid>/status), true if it cannot be read.
func capBit(hexCaps string, n uint) bool {
	v, err := strconv.ParseUint(strings.TrimSpace(hexCaps), 16, 64)
	return err != nil || v&(1<<n) != 0
}

// hostMemBytes is the memory of backend's engine host (docker info).
func hostMemBytes(t *testing.T, backend string) int64 {
	out, err := engineCmd(backend, 30*time.Second, "info", "--format", "{{.MemTotal}}")
	n, perr := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || perr != nil || n <= 0 {
		t.Fatalf("docker info MemTotal: %v %q", err, out)
	}
	return n
}
