//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestContainerHardening checks what a container machine (Debian, sudo,
// no features) withholds from what runs in it, on Docker and Podman, each
// with a harmless probe:
//
//   - kernel keyrings: keyctl is ENOSYS for user and root (the host's
//     keyrings are not the machine's);
//   - socket(AF_ALG) is EPERM for user and root (CVE-2026-31431 on
//     unpatched host kernels);
//   - user namespaces: unshare -U fails for user and root; vmchamp-info
//     and status say userns no;
//   - /work and home are nosuid,nodev: a setuid-root id left in /work runs
//     as the user; root cannot mknod (no MKNOD in the bounding set);
//   - limits: pids.max 16384, memory.max the host's minus a reserve, /tmp
//     at most a quarter of that;
//   - the cgroup root and its files are root's, not user-writable (rootless
//     Podman's keep-id would give them to the user); no process is in it
//     and systemd hands pids down to the user's manager (a process there
//     kept every controller off: "crun: controller pids is not available");
//   - status warns that root in the machine is root on /work on a rootful
//     engine, and (--verbose) that Docker machines run without AppArmor
//     where the host has it.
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
		if out, err := sshAs(t, m, m.rootAlias(), "/work/probe keyring"); err == nil || !strings.Contains(out, "function not implemented") {
			t.Errorf("root's keyring: %v %s", err, out)
		}
	})

	t.Run("af-alg", func(t *testing.T) {
		if out, ok := probe(t, m, "alg"); ok || !strings.Contains(out, "operation not permitted") {
			t.Errorf("the user's socket(AF_ALG): %s", out)
		}
		if out, err := sshAs(t, m, m.rootAlias(), "/work/probe alg"); err == nil || !strings.Contains(out, "operation not permitted") {
			t.Errorf("root's socket(AF_ALG): %v %s", err, out)
		}
	})

	t.Run("userns", func(t *testing.T) {
		for _, who := range []string{"", "sudo "} {
			out := m.sh(t, who+"unshare -U true 2>&1; echo exit=$?; "+who+"unshare -Urn true 2>&1; echo exit=$?")
			if strings.Count(out, "exit=1") != 2 || !strings.Contains(out, "Operation not permitted") {
				t.Errorf("%sunshare -U:\n%s", who, indent(out))
			}
		}
		if in := m.infoJSON(t); in.UserNS == nil || *in.UserNS {
			t.Errorf("vmchamp-info --json userns %v, want false", in.UserNS)
		}
		if out := m.must(t, cmdTimeout, "status"); !regexp.MustCompile(`(?m)^\s*userns\s+no\b`).MatchString(out) {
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
		// A setuid-root id that root (of any machine) leaves in /work
		// grants nothing in the machine.
		out := m.sh(t, "sudo install -m 4755 -o root /usr/bin/id /work/suid-id && /work/suid-id -u; stat -c '%A %u' /work/suid-id")
		if f := strings.Fields(out); len(f) != 3 || f[0] != "1000" || f[1] != "-rwsr-xr-x" {
			t.Errorf("setuid id in /work: %q", out)
		}
		// On the host it stays setuid (nosuid holds only in machines):
		// root's on a rootful engine, a subordinate id's on rootless Podman.
		// Documented; status warns on a rootful engine.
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
		// No process in the root, so systemd could turn the controllers on.
		u := "/sys/fs/cgroup/user.slice/user-$(id -u).slice/user@$(id -u).service"
		got := m.sh(t, "echo \"procs [$(cat /sys/fs/cgroup/cgroup.procs | tr '\\n' ' ')] root [$(cat /sys/fs/cgroup/cgroup.subtree_control)] user [$(cat "+u+"/cgroup.controllers)]\"")
		if !strings.Contains(got, "procs []") || !regexp.MustCompile(`root \[[^]]*\bpids\b[^]]*\] user \[[^]]*\bpids\b`).MatchString(got) {
			t.Errorf("the root cgroup, want no process in it and pids handed down to the user's systemd: %s", got)
		}
		// systemd still manages it: the user's manager runs.
		if got := m.sh(t, "systemctl --user is-system-running 2>&1 || true"); !strings.Contains(got, "running") && !strings.Contains(got, "degraded") {
			t.Errorf("systemctl --user: %q", got)
		}
	})

	t.Run("status-notes", func(t *testing.T) {
		out := m.must(t, cmdTimeout, "status", "--verbose")
		// By the items' labels (check.hostNoteItems).
		if got := hasWords(out, "rootful engine"); got == rootless {
			t.Errorf("rootless %v, rootful warning %v:\n%s", rootless, got, indent(out))
		}
		apparmor := b == "docker" && strings.Contains(security, "apparmor")
		if got := hasWords(out, "AppArmor"); got != apparmor {
			t.Errorf("AppArmor on the host %v, said %v:\n%s", apparmor, got, indent(out))
		}
	})
	t.Run("user-limits", func(t *testing.T) { userLimitsCheck(t, m, rootless) })

	t.Run("info-paths", func(t *testing.T) {
		// VV-5: vmchamp-info names mounts by their machine paths, never
		// the host's.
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
		// Fake limits from a smaller host: the next start must reset
		// them for this host.
		if out, err := engineCmd(b, 30*time.Second, "update", "--memory", "1g", "--memory-swap", "2g", "--pids-limit", "100", m.vmName()); err != nil {
			t.Fatalf("docker update: %v %s", err, out)
		}
		m.must(t, cmdTimeout, "stop")
		// VF-1: a stopped machine on Podman must start again (not fail
		// with "volume <id>: want an absolute, clean path").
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
		userLimitsCheck(t, m, rootless)
	})
	rmAndCheck(t, m)
}

// userLimitsCheck (LC-2): on rootless Podman the machine's per-user limits
// (/proc/sys/user) are half the host's, since its charges count against
// the host user too, and neither user nor root can raise them. On a
// rootful engine the machine user is the host user (documented), so the
// values are the host's.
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
