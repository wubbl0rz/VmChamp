//go:build vmlive

package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// TestContainer is the container backend's story on Docker and on Podman,
// where their engine answers, both at once: Debian only (the distros
// differ in the VM's kernel and boot, not here). It runs beside the
// other backends' matrices (TestVM, TestFeatureMachine).
func TestContainer(t *testing.T) {
	t.Parallel()
	for _, b := range []string{"docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			t.Parallel()
			busy(t)
			t0 := time.Now()
			defer func() { t.Logf("%s: %v", b, time.Since(t0).Round(time.Second)) }()
			containerStory(t, b, plan.Debian)
		})
	}
}

// ctrRebootMax is the bound on a container's reboot inside (7–12 s
// measured): systemd waiting out a stop timeout goes over it.
const ctrRebootMax = 45 * time.Second

func containerStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "main", network: "all"})
	installProbe(t, m)
	deadline := time.Now().Add(cfg.distroTO)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("build-and-start", func(t *testing.T) {
		m.start(t, buildTimeout)
		copyNow(t, m)
		openNow(t, m, "/work")
		checkBooted(t, m)
	}) {
		return
	}
	// Before the others run: then nothing else writes meanwhile.
	st.step("status-writes-nothing", func(t *testing.T) {
		out := writesNothing(t, m, "status")
		wantWords(t, "status", out, m.name, "running")
		writesNothing(t, m, "status", "--verbose")
		writesNothing(t, m, "ls")
		checkState(t, m, parseState(t, m, writesNothing(t, m, "unattended", "status")))
	})
	t.Run("machines", func(t *testing.T) {
		t.Run("main", func(t *testing.T) {
			t.Parallel()
			containerMainStory(t, m, deadline)
		})
		t.Run("isolated", func(t *testing.T) {
			t.Parallel()
			containerIsolatedStory(t, b, d, deadline)
		})
		t.Run("internet", func(t *testing.T) {
			t.Parallel()
			containerInternetStory(t, b, d, deadline)
		})
		if cfg.full {
			t.Run("clone", func(t *testing.T) {
				t.Parallel()
				cloneStory(t, b, d, deadline)
			})
		}
	})
}

func containerMainStory(t *testing.T, m *machine, deadline time.Time) {
	defer m.finish(t)
	st := &stepper{t: t, deadline: deadline}
	st.step("no-sys-admin", func(t *testing.T) { noSysAdmin(t, m) })
	st.check("dns", func(t *testing.T) {
		// Network all (set for this story; the default is internet).
		needInternet(t)
		wantDNS(t, m, "8.8.8.8", false, true)
	})
	// all is netd's (its all policy), as a vm's.
	st.check("netd-all", func(t *testing.T) {
		if got := m.ifaces(t); got != "lo tap0" {
			t.Errorf("interfaces %q, want lo tap0", got)
		}
		if pid, _ := m.netd(); !pidAlive(pid) {
			t.Error("no netd")
		}
		netdAllChecks(t, m)
	})
	st.check("ssh-ports", func(t *testing.T) { sshPortChecks(t, m) })
	// Files of other host users in the home: the rm step removes them.
	st.check("podman-without-feature", func(t *testing.T) {
		needInternet(t)
		podmanWithoutFeature(t, m)
	})
	st.check("root-login", func(t *testing.T) { rootLogin(t, m) })
	st.check("x11-forward", func(t *testing.T) { x11Forward(t, m) })
	st.check("port-forward", func(t *testing.T) { portForwards(t, m) })
	st.check("scp-git", func(t *testing.T) { transfers(t, m) })
	st.step("stop-start", func(t *testing.T) {
		pid, _ := m.netd()
		m.must(t, cmdTimeout, "stop")
		if s := containerState(t, m); s != "exited" {
			t.Errorf("container %s after stop", s)
		}
		if pid != 0 && pidAlive(pid) {
			t.Errorf("netd %d runs after stop", pid)
		}
		stdioStopped(t, m)
		m.start(t, startTimeout)
		copyNow(t, m)
	})
	st.step("stop-start-at-once", func(t *testing.T) {
		// Docker's container list says running for a moment after a stop
		// returned: start must not take it for running (409 "is not
		// running" on its first exec).
		for i := range 5 {
			m.must(t, cmdTimeout, "stop")
			t0 := time.Now()
			m.start(t, startTimeout)
			t.Logf("stop → start %d: start %v", i+1, time.Since(t0).Round(100*time.Millisecond))
		}
		copyNow(t, m)
	})
	st.step("reboot-inside", func(t *testing.T) {
		for i := range cfg.ctrReboots {
			t.Logf("reboot %d of %d", i+1, cfg.ctrReboots)
			t0 := time.Now()
			rebootInside(t, m)
			// 7–12 s; a unit that ignores SIGTERM makes systemd wait
			// out its 90 s stop timeout (the tap client did).
			if took := time.Since(t0); took > ctrRebootMax {
				t.Errorf("reboot %d took %v, want under %v (a unit holding up the stop?)", i+1, took.Round(time.Second), ctrRebootMax)
			}
		}
		checkBooted(t, m)
		noSysAdmin(t, m)
	})
	st.step("poweroff-stays-off", func(t *testing.T) {
		mark := m.bridgeMark()
		t0 := time.Now()
		m.ssh(t, 30*time.Second, "sudo systemctl poweroff")
		// About 3 s.
		waitUntil(t, 30*time.Second, "the container to stop", func() (bool, string) {
			s := containerState(t, m)
			return s == "exited", s
		})
		t.Logf("poweroff: the container stopped after %v", time.Since(t0).Round(100*time.Millisecond))
		waitUntil(t, time.Minute, "the bridge to end", func() (bool, string) {
			p := m.bridgePid()
			return p == 0, fmt.Sprintf("bridge pid %d", p)
		})
		// It stays off: nothing starts it again. The bridge, which
		// starts a rebooted container again, has ended; the engine
		// would at once by a restart policy, which it must not have.
		if p, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.HostConfig.RestartPolicy.Name}}", m.vmName()); err != nil || (p != "" && p != "no") {
			t.Errorf("the container's restart policy: %q %v", p, err)
		}
		for range 5 {
			time.Sleep(time.Second)
			if s := containerState(t, m); s != "exited" {
				t.Fatalf("container %s after poweroff", s)
			}
		}
		if strings.Contains(m.bridgeSince(mark), "starting it again") {
			t.Errorf("the bridge started it again after poweroff:\n%s", indent(m.bridgeSince(mark)))
		}
		m.start(t, startTimeout)
		copyNow(t, m)
	})
	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })
}

// podmanWithoutFeature: Podman installed by hand, without the feature
// podman, gets newuidmap and newgidmap with file capabilities instead of
// the setuid bit (the repair script), also after apt installs them
// anew; but the machine refuses user namespaces (no feature needs
// them), so podman unshare fails. Root then leaves files of other host
// users in the home (a dir of uid 4321, mode 700), which the rm step
// must remove. Rootless Podman itself: TestFeatureMachine.
func podmanWithoutFeature(t *testing.T, m *machine) {
	const apt = "sudo DEBIAN_FRONTEND=noninteractive apt-get -q -y"
	if out, err := m.ssh(t, 10*time.Minute, apt+" update >/dev/null && "+apt+" install podman uidmap >/dev/null"); err != nil {
		t.Fatalf("installing podman: %v\n%s", err, indent(out))
	}
	caps := func(when string) {
		t.Helper()
		out := m.sh(t, `for f in /usr/bin/newuidmap /usr/bin/newgidmap; do stat -c '%A %n' "$f"; /usr/sbin/getcap "$f"; done`)
		for _, want := range []string{"-rwxr-xr-x /usr/bin/newuidmap\n", "/usr/bin/newuidmap cap_setuid=ep\n",
			"-rwxr-xr-x /usr/bin/newgidmap\n", "/usr/bin/newgidmap cap_setgid=ep\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in:\n%s", when, want, indent(out))
			}
		}
	}
	caps("installed")
	if out, err := m.ssh(t, 5*time.Minute, apt+" install --reinstall uidmap >/dev/null"); err != nil {
		t.Fatalf("reinstalling uidmap: %v\n%s", err, indent(out))
	}
	caps("reinstalled")

	out, err := m.ssh(t, 2*time.Minute, "podman unshare cat /proc/self/uid_map 2>&1")
	if err == nil || !strings.Contains(out, "Operation not permitted") {
		t.Errorf("podman unshare without user namespaces: %v\n%s", err, indent(out))
	}
	out, err = m.ssh(t, time.Minute, `h=$HOME; sudo sh -c "mkdir -p $h/other/d && touch $h/other/d/f && chown -R 4321:4321 $h/other && chmod 700 $h/other $h/other/d" 2>&1`)
	if err != nil {
		t.Errorf("files of uid 4321 in the home: %v\n%s", err, indent(out))
	}
	// What rm has to remove.
	uid, others := os.Getuid(), 0
	filepath.WalkDir(m.homeDir(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != uid {
				others++
			}
		}
		return nil
	})
	t.Logf("the home holds %d files of other host users", others)
	if others == 0 {
		t.Error("no files of other users in the home: rm's case is not tested")
	}
	noSysAdmin(t, m)
}

// containerState is the container's state (running, exited, ...).
func containerState(t testing.TB, m *machine) string {
	out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.State.Status}}", m.vmName())
	if err != nil {
		t.Fatalf("inspect %s: %v %s", m.vmName(), err, out)
	}
	return strings.TrimSpace(out)
}

// capSysAdmin is CAP_SYS_ADMIN's bit.
const capSysAdmin = 21

func hasSysAdmin(hexCaps string) bool {
	v, err := strconv.ParseUint(strings.TrimSpace(hexCaps), 16, 64)
	return err != nil || v&(1<<capSysAdmin) != 0
}

// noSysAdmin: no process in the machine has CAP_SYS_ADMIN in its
// bounding set, not even root through a host `docker exec -u <user>`
// and sudo; mount and unshare -m fail. Processes in a user namespace of
// their own (rootless Podman's) have all capabilities in it, which count
// only for what that namespace owns: they are left out.
func noSysAdmin(t testing.TB, m *machine) {
	t.Helper()
	out := m.sh(t, `sudo sh -c 'u=$(readlink /proc/1/ns/user); for p in /proc/[0-9]*; do `+
		`[ "$(readlink $p/ns/user 2>/dev/null)" = "$u" ] && grep -h CapBnd $p/status 2>/dev/null; done | sort | uniq -c'`)
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && hasSysAdmin(f[2]) {
			t.Errorf("processes with CAP_SYS_ADMIN in their bounding set: %s", l)
		}
	}
	u := project.DefaultUser
	out, _ = engineCmd(m.backend, time.Minute, "exec", "-u", u, m.vmName(), "sudo", "-n", "sh", "-c",
		`grep CapBnd /proc/self/status; mount -t tmpfs x /mnt 2>&1 && echo MOUNT-OK; unshare -m true 2>&1 && echo UNSHARE-M-OK; true`)
	if f := strings.Fields(firstLine(out)); len(f) != 2 || f[0] != "CapBnd:" || hasSysAdmin(f[1]) {
		t.Errorf("docker exec -u %s ... sudo: %s", u, out)
	}
	if strings.Contains(out, "MOUNT-OK") || strings.Contains(out, "UNSHARE-M-OK") {
		t.Errorf("mount or unshare -m worked as root through docker exec:\n%s", indent(out))
	}
}

// containerIsolatedStory: a filtered container is on netd's network
// with its rules; a closed one has no network of its own, the bridge
// works over the engine. Both have NET_ADMIN and the tun device as every
// container (for a change in place), the closed one no netd: a tap root
// makes in it gets nothing out. The filtered one switches to internet,
// all and back to filtered while it runs (networkLive). Then the closed one goes closed →
// internet → all → filtered → closed in place, each mode as it should
// be.
func containerIsolatedStory(t *testing.T, b string, d *plan.Distro, deadline time.Time) {
	f := newMachine(t, machineOpts{backend: b, distro: d, role: "filt", network: "filtered"})
	c := newMachine(t, machineOpts{backend: b, distro: d, role: "closed", network: "closed"})
	installProbe(t, f)
	installProbe(t, c)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start-both", func(t *testing.T) {
		for _, m := range []*machine{f, c} {
			t.Run(m.network, func(t *testing.T) {
				t.Parallel()
				m.start(t, buildTimeout) // creates them, may wait for the engine
				copyNow(t, m)
			})
		}
	}) {
		return
	}
	h := listenHost(t)
	// All of netd's rules, but the timed ones' end (a minute, vm only).
	st.check("filtered", func(t *testing.T) { filteredChecks(t, f, h, true, false) })
	st.check("closed", func(t *testing.T) { closedChecks(t, c, h) })
	st.check("root-closed", func(t *testing.T) { rootID(t, c) })
	st.check("netd-filtered", func(t *testing.T) {
		if got := f.ifaces(t); got != "lo tap0" {
			t.Errorf("interfaces %q, want lo tap0", got)
		}
		pid, _ := f.netd()
		cl, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if pid == 0 || !strings.Contains(string(cl), "\x00--mode\x00filtered\x00") || !strings.Contains(string(cl), "\x00--rules\x00") {
			t.Errorf("netd for filtered: %d %q", pid, cl)
		}
	})
	st.step("network-live", func(t *testing.T) { networkLive(t, f, h) })
	st.step("network-timed", func(t *testing.T) { networkTimed(t, f, false) })
	st.check("tap-escape", func(t *testing.T) { tapEscape(t, c) })
	st.check("forward-closed", func(t *testing.T) { portForwards(t, c) })
	st.step("network-in-place", func(t *testing.T) { containerModesInPlace(t, c) })
	st.step("rm", func(t *testing.T) {
		rmAndCheck(t, f)
		rmAndCheck(t, c)
	})
}
