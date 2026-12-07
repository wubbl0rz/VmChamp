//go:build vmlive

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestVM is the vm backend's story, per distro: the base (from the
// QEMU builder, or the kept cache), then the machines of every network
// mode. The guest's checks (boot, network setup, DNS, logins, shares,
// reboots, the kernel's vsock, nested, a package through the distro's
// group) run on every distro; those of vmchamp's host side (its
// commands, the bridge, netd's rules, vsockd, forwards) on one only,
// hostSideDistro: they do not depend on the guest. It runs beside the
// other backends' matrices (TestContainer, TestFeatureMachine);
// VMCHAMP_LIVE_MACHINES is the cap on machines at once.
func TestVM(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh on PATH")
	}
	for _, d := range cfg.distros {
		holdBase(d)
	}
	t.Parallel()
	sem := make(chan struct{}, cfg.parallel)
	for _, d := range cfg.distros {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			busy(t)
			t0 := time.Now()
			var base string
			t.Cleanup(func() {
				t.Logf("%s on vm: %v", d.Name, time.Since(t0).Round(time.Second))
				pruneBuilder(t)
				dropBase(d, base)
			})
			vmDistro(t, d, &base)
		})
	}
}

// vmDistro: the internet machine builds the base and goes on with its
// story, while the isolated machines (filtered and closed at once) and,
// in full mode, network all (host side only) and clone run theirs.
func vmDistro(t *testing.T, d *plan.Distro, base *string) {
	host := d == hostSideDistro()
	main := newMachine(t, machineOpts{backend: "vm", distro: d, role: "main", network: "internet"})
	installProbe(t, main)
	deadline := time.Now().Add(cfg.distroTO)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("build-and-start", func(t *testing.T) {
		// The base disks before the start: a kept cache's, and those
		// of this run's earlier tests (TestBridgeAudit makes the first
		// distro's).
		had := baseDisks(live.cache)
		t0 := time.Now()
		out := main.start(t, buildTimeout)
		// Wall clock: distros at once show whether their builds overlap.
		t.Logf("%s: first start %s → %s", d.Name, t0.Format("15:04:05"), time.Now().Format("15:04:05"))
		*base = baseOf(main)
		if had[*base] {
			// No builder, no build.
			if strings.Contains(out, "building the image") || strings.Contains(out, "making the disk") || strings.Contains(out, "vmchamp-builder-vm") {
				t.Errorf("the base disk was there, but the start built or booted the builder:\n%s", indent(out))
			}
			t.Logf("the base disk was there already (%.12s)", *base)
		} else {
			builtInBuilder(t, out, *base)
		}
		// At once, before anything else (never "no bridge").
		copyNow(t, main)
		openNow(t, main, "/work")
		checkBooted(t, main)
	}) {
		return
	}
	if host {
		// Before its other machines run: less writes meanwhile.
		st.step("status-writes-nothing", func(t *testing.T) { statusWritesNothing(t, main) })
	}
	pruneBuilder(t)
	t.Run("machines", func(t *testing.T) {
		t.Run("internet", func(t *testing.T) {
			t.Parallel()
			vmMainStory(t, main, deadline, host)
		})
		t.Run("isolated", func(t *testing.T) {
			t.Parallel()
			vmIsolatedStory(t, d, deadline, host)
		})
		if cfg.full && host {
			t.Run("all", func(t *testing.T) {
				t.Parallel()
				vmAllStory(t, d, deadline)
			})
		}
		if cfg.full {
			t.Run("clone", func(t *testing.T) {
				t.Parallel()
				cloneStory(t, "vm", d, deadline)
			})
		}
	})
}

// builtInBuilder: the base disk base was not there before TestVM's
// first start of its distro (out its output): whichever start of the
// run made it (this one, or another test's of the distro meanwhile:
// the matrices run side by side) built it in the builder (the harness's
// VMCHAMP_ENGINE=vm), never on the host's engine. That a fresh build is
// one of this start, after it began, is TestBaseBuild's (builder).
func builtInBuilder(t *testing.T, out, base string) {
	t.Helper()
	b, ok := baseRecord(base)
	switch {
	case !ok:
		t.Errorf("no record of the base disk %.12s in the bases file:\n%s", base, indent(out))
	case b.Via != engine.ViaBuilder:
		t.Errorf("the base was built via %q, want the builder (%q):\n%s", b.Via, engine.ViaBuilder, indent(out))
	}
}

// baseRecord is the record (vmchamp-bases.json in the run's cache) of
// the base disk disk, of whichever engine.
func baseRecord(disk string) (engine.Base, bool) {
	raw, err := os.ReadFile(filepath.Join(live.cache, "vmchamp", "vm", "vmchamp-bases.json"))
	if err != nil {
		return engine.Base{}, false
	}
	var bases map[string]map[string]engine.Base
	if json.Unmarshal(raw, &bases) != nil {
		return engine.Base{}, false
	}
	for _, refs := range bases {
		for _, b := range refs {
			if b.Disk == disk && disk != "" {
				return b, true
			}
		}
	}
	return engine.Base{}, false
}

func statusWritesNothing(t *testing.T, m *machine) {
	out := writesNothing(t, m, "status")
	if !regexp.MustCompile(m.name + `\s+running`).MatchString(out) {
		t.Errorf("status does not say running:\n%s", indent(out))
	}
	out = writesNothing(t, m, "status", "--verbose")
	if !regexp.MustCompile(`machine\s+.* · disk \S+ \S+ of `).MatchString(out) {
		t.Errorf("status --verbose does not show the disk use:\n%s", indent(out))
	}
	// What vm needs of the host: self status's (its exit may be 1 for
	// the host's problems: the report is there).
	out, _ = m.run(t, cmdTimeout, "self", "status", "--verbose")
	for _, want := range []string{"qemu", "virtiofsd", "vhost-device-vsock"} {
		if !strings.Contains(out, want) {
			t.Errorf("self status --verbose does not show %q:\n%s", want, indent(out))
		}
	}
	out = writesNothing(t, m, "ls")
	if !regexp.MustCompile(m.name + `\s+running.*· vm`).MatchString(out) {
		t.Errorf("ls does not list it running on vm:\n%s", indent(out))
	}
	writesNothing(t, m, "logs")
	writesNothing(t, m, "status", "--ssh-config")
	checkState(t, m, parseState(t, m, writesNothing(t, m, "unattended", "status")))
}

// vmMainStory: network internet, and the machine's life: start on a
// running machine, stop and start, reboots inside, qemu killed, logs;
// in full mode nested and a replace in a terminal; rm. Without host
// (not hostSideDistro) the guest's part only: stop and start, network,
// DNS, logins, X11, scp and git, shares, reboots, nested, the guest
// binary, reclaim, SELinux.
func vmMainStory(t *testing.T, m *machine, deadline time.Time, host bool) {
	// Its slot is free once the story ends, also after a failure.
	defer m.finish(t)
	st := &stepper{t: t, deadline: deadline}
	if host {
		st.step("start-running", func(t *testing.T) {
			before := m.bootID(t)
			out := m.start(t, startTimeout)
			if strings.Contains(out, "starting the machine") || m.bootID(t) != before {
				t.Errorf("start on a running machine started it again:\n%s", indent(out))
			}
			copyNow(t, m)
		})
		st.step("bridge-hung", func(t *testing.T) { bridgeHung(t, m) })
	}
	st.step("stop-start", func(t *testing.T) {
		out := m.must(t, cmdTimeout, "stop")
		if !strings.Contains(out, "stopped "+m.name) {
			t.Errorf("stop says:\n%s", indent(out))
		}
		if pid := m.pidOf("qemu.pid"); pidAlive(pid) {
			t.Errorf("qemu (%d) still runs after stop", pid)
		}
		if out := m.must(t, cmdTimeout, "ls"); !regexp.MustCompile(m.name + `\s+stopped`).MatchString(out) {
			t.Errorf("ls after stop:\n%s", indent(out))
		}
		stdioStopped(t, m)
		m.start(t, startTimeout)
		copyNow(t, m)
	})
	st.check("network-internet", func(t *testing.T) { internetChecks(t, m) })
	st.check("dns", func(t *testing.T) { internetDNS(t, m) })
	st.check("root-login", func(t *testing.T) { rootLogin(t, m) })
	st.check("x11-forward", func(t *testing.T) { x11Forward(t, m) })
	if host {
		st.check("port-forward", func(t *testing.T) { portForwards(t, m) })
	}
	st.check("scp-git", func(t *testing.T) { transfers(t, m) })
	st.check("share-modes", func(t *testing.T) { shareModes(t, m) })
	st.step("reboot-inside", func(t *testing.T) {
		for i := range cfg.reboots {
			t.Logf("reboot %d of %d", i+1, cfg.reboots)
			rebootInside(t, m, `checking that the machine keeps out of the LAN`)
		}
		checkBooted(t, m)
	})
	if host {
		vmHostSteps(st, m)
	}
	if cfg.full {
		st.check("nested", func(t *testing.T) { nestedStory(t, m) })
	}
	st.check("guest-bin", func(t *testing.T) { guestBinCheck(t, m) })
	st.check("reclaim", func(t *testing.T) { reclaimCheck(t, m) })
	st.check("selinux", func(t *testing.T) { selinuxCheck(t, m) })
	if cfg.full && host {
		// Last: the new machine has no sudo, which the checks above need.
		st.step("outdated-replace", func(t *testing.T) { outdatedReplace(t, m) })
	}
	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })
}

// vmHostSteps are the internet machine's steps of vmchamp's host side:
// qemu killed (status, the bridge, start again), logs, the console
// log's cap.
func vmHostSteps(st *stepper, m *machine) {
	st.step("kill-qemu", func(t *testing.T) {
		pid := m.pidOf("qemu.pid")
		if !pidAlive(pid) {
			t.Fatalf("no qemu pid")
		}
		// The console log after the start has the new boot only.
		m.sh(t, "echo "+killConsoleMark+" | sudo tee /dev/ttyS0 >/dev/null")
		waitUntil(t, 30*time.Second, "the mark in the console log", func() (bool, string) {
			b, _ := os.ReadFile(filepath.Join(m.vmDir(), "console.log"))
			return strings.Contains(string(b), killConsoleMark), fmt.Sprintf("%d bytes", len(b))
		})
		mark := m.bridgeMark()
		syscall.Kill(pid, syscall.SIGKILL)
		waitUntil(t, 30*time.Second, "status to say stopped", func() (bool, string) {
			out, _ := m.run(t, cmdTimeout, "status")
			return regexp.MustCompile(m.name + `\s+stopped`).MatchString(out), out
		})
		m.waitBridge(t, mark, time.Minute, `machine gone`, `bridge: ended`)
		m.start(t, startTimeout)
		copyNow(t, m)
		checkBooted(t, m)
	})
	st.check("logs", func(t *testing.T) {
		consoleLogin(t, m)
		out := m.must(t, cmdTimeout, "logs", "--console")
		if strings.Contains(out, killConsoleMark) {
			t.Errorf("logs --console shows the boot before kill-qemu:\n%s", indent(tail(out, 20)))
		}
		out = m.must(t, cmdTimeout, "logs", "--bridge")
		if !strings.Contains(out, "--serve ready") {
			t.Errorf("logs --bridge:\n%s", indent(tail(out, 20)))
		}
		out = m.must(t, cmdTimeout, "logs", "--path")
		for _, want := range []string{m.bridgeLogPath(), filepath.Join(m.vmDir(), "console.log")} {
			if !strings.Contains(out, want) {
				t.Errorf("logs --path lacks %s:\n%s", want, indent(out))
			}
		}
	})
	if cfg.full {
		st.check("console-cap", func(t *testing.T) { consoleCap(t, m) })
	}
}

// killConsoleMark is what kill-qemu writes to the console before the kill.
const killConsoleMark = "vmchamp-live-before-kill"

// consoleLogin waits for getty's login prompt in logs --console: the
// boot that ran last is in the console log (each start begins it anew).
// The prompt may come a moment after the machine says it runs (getty is
// Type=idle), so a check right after a boot waits for it.
func consoleLogin(t *testing.T, m *machine) {
	t.Helper()
	waitUntil(t, 30*time.Second, "login: in logs --console", func() (bool, string) {
		out, _ := m.run(t, cmdTimeout, "logs", "--console")
		return strings.Contains(out, "login:"), tail(out, 20)
	})
}

// consoleMax is where the suite has vmchamp cut a console log
// (VMCHAMP_CONSOLE_MAX; vmchamp's own cut is 8 MiB, engine.consoleMax):
// a serial port takes about 25 KB/s. Kept small: a guest flooding its
// serial console can stall long enough (Fedora's kernel: ~30 s for
// 1.5 MiB) for ssh's keepalive to give up.
const consoleMax = 128 << 10

// consoleCap: root in the guest writes 1.5 times the cap to the serial
// console, detached from the ssh session (systemd-run), so a slow port
// can't hold ssh; the console log stays at its cap (the rest in
// console.log.1) and logs --console still shows it.
func consoleCap(t *testing.T, m *machine) {
	const capped = consoleMax
	out, err := m.ssh(t, cmdTimeout, `sudo systemd-run --quiet --collect sh -c 'head -c `+strconv.Itoa(capped*3/2)+` /dev/zero | tr "\0" x > /dev/ttyS0; echo > /dev/ttyS0; echo vmchamp-console-cap-done > /dev/ttyS0'`)
	if err != nil {
		t.Fatalf("writing to the console: %v %s", err, out)
	}
	log := filepath.Join(m.vmDir(), "console.log")
	waitUntil(t, 2*time.Minute, "the end of the flood in the console log", func() (bool, string) {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "vmchamp-console-cap-done"), fmt.Sprintf("%d bytes", len(b))
	})
	cur, err1 := os.Stat(log)
	prev, err2 := os.Stat(log + ".1")
	if err1 != nil || err2 != nil {
		t.Fatalf("console logs: %v, %v", err1, err2)
	}
	if cur.Size() > capped || prev.Size() != capped {
		t.Errorf("console.log %d bytes, console.log.1 %d: want at most %d each", cur.Size(), prev.Size(), capped)
	}
	if out := m.must(t, cmdTimeout, "logs", "--console"); !strings.Contains(out, "vmchamp-console-cap-done") {
		t.Errorf("logs --console after the flood:\n%s", indent(tail(out, 5)))
	}
}

// internetChecks: network internet reaches the internet, but neither
// the host (its 127.0.0.1 through the alias, its LAN address) nor a
// listener there sees a connection.
func internetChecks(t *testing.T, m *machine) {
	h := listenHost(t)
	_, alias := netdNet(t, m)
	if out, ok := probeTCP(t, m, alias+":"+h.port()); ok {
		t.Errorf("reached the host's loopback through %s: %s", alias, out)
	}
	if lan := hostLANAddr(); lan != "" {
		if out, ok := probeTCP(t, m, lan+":"+h.port()); ok {
			t.Errorf("reached the host's LAN address %s: %s", lan, out)
		}
	}
	if n := h.hits.Load(); n > 0 {
		t.Errorf("the host's listener got %d connections from network internet", n)
	}
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+hostOf(cfg.internet)); err != nil {
		t.Errorf("DNS: %v %s", err, out)
	}
	needInternet(t)
	if code, out := curl(t, m, "", cfg.internet); !okCode(code) {
		t.Errorf("%s from network internet: %s", cfg.internet, out)
	}
	if out, err := m.ssh(t, sshTimeout, "ping -c1 -W5 "+hostOf(cfg.internet)+" 2>&1 || true"); err == nil {
		t.Logf("ping: %s", firstLine(strings.TrimSpace(out)))
	}
}

// internetDNS: network internet answers DNS to its own resolver
// (netd, 10.0.2.1 unless the host is on 10.0.2.0/24) and to one on the
// internet, over UDP and TCP, but not to the LAN's resolvers.
func internetDNS(t *testing.T, m *machine) {
	needInternet(t)
	gw, _ := netdNet(t, m)
	wantDNS(t, m, gw, false, true)
	wantDNS(t, m, "8.8.8.8", false, true)
	wantDNS(t, m, "8.8.8.8", true, true)
	lan := hostPrivateResolvers()
	if len(lan) == 0 {
		t.Skip("the host has no resolver on a private address to try")
	}
	for _, r := range lan {
		wantDNS(t, m, r, false, false)
		wantDNS(t, m, r, true, false)
	}
}

// vmAllStory: network all reaches the host's loopback through the
// alias, its LAN address and the internet.
func vmAllStory(t *testing.T, d *plan.Distro, deadline time.Time) {
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: "all", network: "all"})
	installProbe(t, m)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start", func(t *testing.T) { m.start(t, startTimeout); copyNow(t, m) }) {
		return
	}
	st.check("network-all", func(t *testing.T) { netdAllChecks(t, m) })
	st.check("selinux", func(t *testing.T) { selinuxCheck(t, m) })
	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })
}

// netdAllChecks: network all on netd reaches the host's loopback through
// the alias, its LAN address, the internet and DNS from 8.8.8.8.
func netdAllChecks(t *testing.T, m *machine) {
	h := listenHost(t)
	gw, alias := netdNet(t, m)
	if out, ok := probeTCP(t, m, alias+":"+h.port()); !ok {
		t.Errorf("the host's loopback through %s: %s", alias, out)
	}
	if lan := hostLANAddr(); lan != "" {
		if out, ok := probeTCP(t, m, lan+":"+h.port()); !ok {
			t.Errorf("the host's LAN address %s: %s", lan, out)
		}
	}
	if h.hits.Load() == 0 {
		t.Errorf("the host's listener got no connection")
	}
	needInternet(t)
	if code, out := curl(t, m, "", cfg.internet); !okCode(code) {
		t.Errorf("%s from network all: %s", cfg.internet, out)
	}
	wantDNS(t, m, "8.8.8.8", false, true)
	wantDNS(t, m, gw, false, true)
}

// vmIsolatedStory: a filtered machine (netd's network card, the
// rules), switched while it runs to internet, all and back to filtered
// (networkLive), then changed in place by a restart to all, internet
// and back to filtered; and a closed one, reached over vsock only, at
// once. Without host (not hostSideDistro) the guest's part: filtered's
// core (its network card, DNS, the rules added, a package through the
// distro's group), closed's, root, vsockd killed (the guest's vsock
// after a reset), the vsock probes, reboots, SELinux, closed → filtered
// → closed in place (a network card that comes and goes); the clock
// after a pause also on alma8 (the oldest kernel).
func vmIsolatedStory(t *testing.T, d *plan.Distro, deadline time.Time, host bool) {
	f := newMachine(t, machineOpts{backend: "vm", distro: d, role: "filt", network: "filtered"})
	c := newMachine(t, machineOpts{backend: "vm", distro: d, role: "closed", network: "closed"})
	installProbe(t, f)
	installProbe(t, c)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start-both", func(t *testing.T) {
		for _, m := range []*machine{f, c} {
			t.Run(m.network, func(t *testing.T) {
				t.Parallel()
				m.start(t, startTimeout)
				copyNow(t, m)
			})
		}
	}) {
		return
	}
	h := listenHost(t)
	// netd's rules beyond the core, the timed rule's end live: host side.
	st.check("filtered", func(t *testing.T) { filteredChecks(t, f, h, host, host) })
	st.check("closed", func(t *testing.T) { closedChecks(t, c, h) })
	st.check("root-closed", func(t *testing.T) { rootID(t, c) })
	if host || d.Name == "alma8" {
		// Closed: no NTP could put it right either.
		st.check("clock-after-pause", func(t *testing.T) { clockAfterPause(t, c) })
	}
	st.step("kill-vsockd", func(t *testing.T) {
		pid := c.pidOf("vsockd.pid")
		if !pidAlive(pid) || exeName(pid) != "vhost-device-vsock" {
			t.Fatalf("vsockd.pid %d: not a running vhost-device-vsock (%s)", pid, exeName(pid))
		}
		confined(t, pid)
		syscall.Kill(pid, syscall.SIGKILL)
		waitUntil(t, 30*time.Second, "vhost-device-vsock started again", func() (bool, string) {
			n := c.pidOf("vsockd.pid")
			return n != pid && pidAlive(n) && exeName(n) == "vhost-device-vsock", "vsockd.pid: " + strconv.Itoa(n)
		})
		confined(t, c.pidOf("vsockd.pid"))
		waitUntil(t, 60*time.Second, "ssh over vsock again", func() (bool, string) {
			out, err := c.ssh(t, 20*time.Second, "true")
			return err == nil, out
		})
		copyNow(t, c)
	})
	if host {
		st.check("vsockd-cage", func(t *testing.T) { vsockCage(t, c) })
	}
	if cfg.full {
		st.check("vsock-probes", func(t *testing.T) { vsockProbes(t, f, c) })
		st.step("reboot-filtered", func(t *testing.T) {
			for i := range cfg.reboots {
				t.Logf("reboot %d of %d", i+1, cfg.reboots)
				rebootInside(t, f, `checking that the machine keeps out of the LAN`)
			}
			if code, out := curl(t, f, "", allowedURL()); !okCode(code) {
				t.Errorf("%s after the reboot: %s", allowedURL(), out)
			}
		})
		st.step("reboot-closed", func(t *testing.T) {
			rebootInside(t, c, `checking that the machine is isolated`)
		})
	}
	st.check("selinux", func(t *testing.T) {
		selinuxCheck(t, f)
		selinuxCheck(t, c)
	})
	if host {
		st.step("network-live", func(t *testing.T) { networkLive(t, f, h) })
		st.step("network-timed", func(t *testing.T) { networkTimed(t, f, true) })
		st.step("network-in-place", func(t *testing.T) { filteredInPlace(t, f) })
		st.check("forward-closed", func(t *testing.T) { portForwards(t, c) })
	}
	st.step("closed-in-place", func(t *testing.T) { closedInPlace(t, c, h) })
	st.step("rm", func(t *testing.T) {
		rmAndCheck(t, f)
		rmAndCheck(t, c)
	})
}

// closedInPlace: m (closed) goes to filtered and back to closed, each by
// vmchamp network (saved: a running machine cannot switch into or out
// of closed, it keeps its mode), stop and start: in place (no new
// machine); filtered has netd's network card and goes by the rules (the
// allowed URL, not the denied one); closed again has only lo and
// nothing gets out (closedChecks).
func closedInPlace(t *testing.T, m *machine, h *hostListener) {
	saveRules(t, m, []string{allowedRule() + " # the internet URL"})
	for _, n := range []string{"filtered", "closed"} {
		t.Run(n, func(t *testing.T) {
			prev := m.network
			if out := m.must(t, cmdTimeout, "network", n); !strings.Contains(out, "at the next start") {
				t.Errorf("network %s on a running %s machine:\n%s", n, prev, indent(out))
			}
			if prev == "closed" {
				noNIC(t, m)
			}
			m.must(t, cmdTimeout, "stop")
			m.network = n
			t0 := time.Now()
			out := m.start(t, startTimeout)
			t.Logf("%s → %s: start %v", prev, n, time.Since(t0).Round(100*time.Millisecond))
			if !strings.Contains(out, "network "+prev+" → "+n) || strings.Contains(out, "creating the machine") {
				t.Errorf("start after the change to %s:\n%s", n, indent(out))
			}
			copyNow(t, m)
			if n == "closed" {
				closedChecks(t, m, h)
				return
			}
			if gw, _ := netdNet(t, m); gw == "" {
				t.Errorf("filtered: no default route through netd")
			}
			needInternet(t)
			if code, cout := curl(t, m, "", allowedURL()); !okCode(code) {
				t.Errorf("%s in filtered: %s", allowedURL(), cout)
			}
			if code, cout := curl(t, m, "", cfg.denied); okCode(code) {
				t.Errorf("%s in filtered: %s", cfg.denied, cout)
			}
		})
	}
}

// filteredInPlace: m (filtered, its rules edited by filteredChecks)
// goes to all, internet and back to filtered, each by stop, the setting
// and start: in place (no new machine), netd's mode changes; the
// rules count again in filtered.
func filteredInPlace(t *testing.T, m *machine) {
	for _, n := range []string{"all", "internet", "filtered"} {
		t.Run(n, func(t *testing.T) {
			prev := m.network
			m.must(t, cmdTimeout, "stop")
			if n == "filtered" {
				// filteredAny left only the rest of the internet (its
				// deny removed): the rules again without it, set while
				// the machine is stopped, count once it is filtered.
				saveRules(t, m, []string{allowedRule() + " # the internet URL"})
			}
			m.setSetting(t, "network", n)
			m.network = n
			out := m.start(t, startTimeout)
			if !strings.Contains(out, "network "+prev+" → "+n) || strings.Contains(out, "creating the machine") {
				t.Errorf("start after the change to %s:\n%s", n, indent(out))
			}
			if n != "all" && !strings.Contains(out, "checking that the machine keeps out of the LAN") {
				t.Errorf("start did not check the LAN in %s:\n%s", n, indent(out))
			}
			needInternet(t)
			code, cout := curl(t, m, "", cfg.denied)
			if okCode(code) != (n != "filtered") {
				t.Errorf("%s in %s: %s", cfg.denied, n, cout)
			}
			if code, cout := curl(t, m, "", allowedURL()); !okCode(code) {
				t.Errorf("%s in %s: %s", allowedURL(), n, cout)
			}
			if n == "all" {
				sshPortChecks(t, m)
			}
		})
	}
}

// allowedURL is what the rules let through: the internet URL.
func allowedURL() string { return cfg.internet }

// allowedRule is the rule that lets allowedURL through: HTTPS to its
// name.
func allowedRule() string { return "allow name/https " + hostOf(allowedURL()) + ":@https" }

// distroGroup is the name of d's group of package mirrors, with its @
// (as vmchamp names it: the family, @debian for debian-sid, @alma for
// alma10).
func distroGroup(d *plan.Distro) string {
	n, _, _ := strings.Cut(d.Name, "-")
	return "@" + strings.TrimRight(n, "0123456789")
}

// filteredChecks: m in network mode filtered, its rules empty so far:
// netd's network card and DNS; nothing gets
// out until filter add, which applies at once, makes the rules file
// with the commented suggestions (the distro's group) and says of
// ip/tcp github.com:@ssh that nothing checks a name there. Then the
// allowed name and the distro's group (@distro, vmchamp's: a package
// installs) get out by name, nothing else: another name is NXDOMAIN,
// other DNS servers are out of reach, a forged TLS server name or HTTP
// Host on an allowed address is cut, a raw address, a port without a
// rule and the LAN are refused; github.com:22 is reached by its
// addresses. filter test names the deciding rule of an allowed and a
// denied target. With more (netd's rules, host side: not on every
// distro) a timed rule (filteredTimed; with expiry its end live, which
// waits a minute) and other rules, each live: filteredNames,
// filteredLAN, filteredICMP, filteredAny. The groups: TestGroups.
func filteredChecks(t *testing.T, m *machine, h *hostListener, more, expiry bool) {
	gw, _ := netdNet(t, m)
	if gw == "" {
		t.Fatalf("no default route through netd")
	}
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+allowed); err == nil {
		t.Errorf("%s resolves before filter add: %s", allowed, out)
	}
	// netd's DNS answers (NXDOMAIN), over UDP and TCP; no other.
	wantDNS(t, m, gw, false, true)
	wantDNS(t, m, gw, true, true)
	wantDNS(t, m, "8.8.8.8", false, false)
	wantDNS(t, m, "8.8.8.8", true, false)
	needInternet(t)
	if code, out := curl(t, m, "", allowedURL()); okCode(code) {
		t.Errorf("%s before filter add: %s", allowedURL(), out)
	}
	_, statErr := os.Stat(m.rulesFile())
	newFile := errors.Is(statErr, fs.ErrNotExist)
	lines := []string{
		allowedRule() + " # the internet URL",
		"allow ip/tcp github.com:@ssh",
		"allow name/http @distro:@http",
		"allow name/https @distro:@https",
	}
	var added string
	for _, l := range lines {
		// A comment goes in --note (a # in the rule is refused).
		rule, note, ok := strings.Cut(l, " # ")
		words := strings.Fields(rule)
		if ok {
			words = append([]string{"--note", note}, words...)
		}
		added += addRule(t, m, words...)
	}
	if !strings.Contains(added, "added rule 2: allow ip/tcp github.com:@ssh · tcp to the addresses netd hands out for github.com on port 22 (no name check: whatever answers there)") {
		t.Errorf("filter add did not say that ip/tcp github.com:@ssh checks no name:\n%s", indent(added))
	}
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !regexp.MustCompile(`(?m)^\s+1  `+regexp.QuoteMeta(allowedRule())+`\s+HTTPS to `+regexp.QuoteMeta(allowed)+` \(name checked\)  # the internet URL$`).MatchString(out) ||
		!strings.Contains(out, "rule 2 (allow ip/tcp github.com:@ssh) takes github.com, a shared host") {
		t.Errorf("rules (numbered, in words, with the shared-host info of github.com): %v\n%s", err, indent(out))
	}
	// The first filter add made the file: vmchamp's head, the distro's
	// group suggested (commented out), then the rules added.
	if newFile {
		b, err := os.ReadFile(m.rulesFile())
		dg := distroGroup(m.distro)
		if err != nil || !strings.Contains(string(b), "\n# allow name/http "+dg+":@http ") || !strings.Contains(string(b), "\n# allow name/https "+dg+":@https ") ||
			!strings.Contains(string(b), "\n"+allowedRule()+"  # the internet URL\n") {
			t.Errorf("the new rules file lacks the suggestions for %s or the rules: %v\n%s", dg, err, indent(string(b)))
		}
	} else {
		t.Logf("the rules file was there before filter add (%v): no check of a new file's suggestions", statErr)
	}
	// The very next request: no wait, no restart.
	if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
		t.Errorf("%s right after filter add: %s", allowedURL(), out)
	}
	ip := firstIPv4(m.sh(t, "getent ahostsv4 "+allowed+" || true"))
	if ip == "" {
		t.Fatalf("%s does not resolve after filter add", allowed)
	}
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+denied); err == nil {
		t.Errorf("%s resolves (no rule): %s", denied, out)
	}
	filterTestChecks(t, m)
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s after filter add (no rule): %s", cfg.denied, out)
	}
	// Forged names on an allowed name's address.
	if code, out := curl(t, m, "--resolve "+denied+":443:"+ip, "https://"+denied+"/"); okCode(code) {
		t.Errorf("TLS server name %s on %s's address: %s", denied, allowed, out)
	}
	if code, out := curl(t, m, "-H 'Host: "+denied+"'", "http://"+ip+"/"); okCode(code) {
		t.Errorf("HTTP Host %s on %s's address: %s", denied, allowed, out)
	}
	// An address the DNS did not hand out, a port without a rule.
	if code, out := curl(t, m, "", "https://1.1.1.1/"); okCode(code) {
		t.Errorf("reached https://1.1.1.1/: %s", out)
	}
	if out, ok := probeTCP(t, m, ip+":22"); ok {
		t.Errorf("reached %s:22 (no rule): %s", ip, out)
	}
	if gh := firstIPv4(m.sh(t, "getent ahostsv4 github.com || true")); gh == "" {
		t.Errorf("github.com does not resolve (allow github.com:22)")
	} else {
		if out, ok := probeTCP(t, m, gh+":22"); !ok {
			t.Errorf("github.com:22 (allow ip/tcp github.com:@ssh, by its addresses): %s", out)
		}
	}
	if lan := hostLANAddr(); lan != "" {
		before := h.hits.Load()
		if out, ok := probeTCP(t, m, lan+":"+h.port()); ok || h.hits.Load() != before {
			t.Errorf("reached the host's %s: %s", lan, out)
		}
	}
	// A package from the distro's repositories (vmchamp's group of
	// them, @distro), with its package manager.
	if out, err := m.ssh(t, 10*time.Minute, pkgInstall("tree")+" 2>&1 && tree --version"); err != nil {
		t.Errorf("install tree: %v\n%s", err, indent(tail(out, 30)))
	}
	// Each refusal in the bridge log (tried again if the log's burst
	// dropped it), the denied name once a minute at most.
	deniedLogged(t, m, 0, "deny dns "+denied, func(log string) bool { return strings.Contains(log, "deny dns "+denied+":") }, func() {
		m.ssh(t, sshTimeout, "getent hosts "+denied)
	})
	deniedLogged(t, m, 0, "TLS server name "+denied, func(log string) bool { return strings.Contains(log, "TLS server name "+denied) }, func() {
		curl(t, m, "--resolve "+denied+":443:"+ip, "https://"+denied+"/")
	})
	// A forged Host on the allowed name's address, port 80: where a
	// name/http rule holds that address (Debian: @distro has
	// deb.debian.org) netd reads the Host and refuses it; elsewhere no
	// rule for port 80 holds the address, so it is refused by address
	// before any byte (NETD-1/2: a name/ rule takes only its own names'
	// addresses).
	deniedLogged(t, m, 0, "HTTP Host "+denied+" or "+ip+":80 by address", func(log string) bool {
		return strings.Contains(log, "HTTP Host "+denied) || strings.Contains(log, "deny tcp "+ip+":80:")
	}, func() {
		curl(t, m, "-H 'Host: "+denied+"'", "http://"+ip+"/")
	})
	deniedLogged(t, m, 0, ip+":22 without a rule", func(log string) bool { return strings.Contains(log, ":@ssh would)") }, func() {
		probeTCP(t, m, ip+":22")
	})
	if log := m.bridgeSince(0); strings.Count(log, "deny dns "+denied+":") > 3 {
		t.Errorf("the bridge log names the refused %s more than once a minute:\n%s", denied, indent(tail(log, 30)))
	}
	blockedChecks(t, m, denied)
	// status exits 1 for any error on the host (low disk, say): only
	// its lines count here.
	// (Infos, as the shared host, show with status --verbose only.)
	if out, _ := m.run(t, cmdTimeout, "status"); !regexp.MustCompile(`rules\s+4 rules`).MatchString(out) {
		t.Errorf("status of a filtered machine:\n%s", indent(out))
	}
	if out := m.sh(t, "vmchamp-info"); !strings.Contains(out, "network     filtered · 4 rules (change them on the host: vmchamp filter)") || !strings.Contains(out, "gateway") || !regexp.MustCompile(`host\s+\d+\.\d+\.\d+\.254`).MatchString(out) {
		t.Errorf("vmchamp-info of a filtered machine:\n%s", indent(out))
	}
	infoFilterChecks(t, m, denied)
	if !more {
		return
	}
	t.Run("timed", func(t *testing.T) { filteredTimed(t, m, expiry) })
	t.Run("names", func(t *testing.T) { filteredNames(t, m, h, ip) })
	t.Run("lan", func(t *testing.T) { filteredLAN(t, m) })
	t.Run("icmp", func(t *testing.T) { filteredICMP(t, m) })
	t.Run("any", func(t *testing.T) { filteredAny(t, m, h, ip) })
}

// infoFilterChecks: in m (filtered, the rules of filteredChecks, one
// with a comment; denied blocked by blockedChecks), vmchamp-info filter
// shows the rules in words without the comment, --json has them too;
// filter test says allowed (exit 0) and denied (exit 1) with the rule
// to ask for; filter blocked lists denied.
func infoFilterChecks(t *testing.T, m *machine, denied string) {
	t.Helper()
	allowed := hostOf(allowedURL())
	out := m.sh(t, "vmchamp-info filter")
	t.Logf("vmchamp-info filter:\n%s", indent(out))
	t.Logf("vmchamp-info filter test %s, blocked:\n%s", denied, indent(m.sh(t, "vmchamp-info filter test "+denied+"; vmchamp-info filter blocked")))
	if !strings.Contains(out, "network rules · 4 rules (change them on the host: vmchamp filter)") ||
		!regexp.MustCompile(`(?m)^\s+1  `+regexp.QuoteMeta(allowedRule())+`\s+HTTPS to `+regexp.QuoteMeta(allowed)+` \(name checked\)$`).MatchString(out) ||
		!strings.Contains(out, "allow ip/tcp github.com:@ssh") || !strings.Contains(out, "@distro") {
		t.Errorf("vmchamp-info filter:\n%s", indent(out))
	}
	if j := m.sh(t, "vmchamp-info --json"); !strings.Contains(j, `"text": "`+allowedRule()+`"`) || strings.Contains(j, "the internet URL") {
		t.Errorf("vmchamp-info --json, the rules:\n%s", indent(j))
	}
	for _, o := range []string{out, m.sh(t, "vmchamp-info"), m.sh(t, "vmchamp-info --json"), m.sh(t, "vmchamp-info filter blocked")} {
		if strings.Contains(o, "the internet URL") || strings.Contains(o, "#") {
			t.Errorf("a comment of the rules file in the machine:\n%s", indent(o))
		}
	}
	if got := m.sh(t, "vmchamp-info filter test "+allowedURL()+"; echo rc=$?"); !strings.Contains(got, "allowed by rule 1: "+allowedRule()) || !strings.Contains(got, "rc=0") {
		t.Errorf("vmchamp-info filter test %s:\n%s", allowedURL(), indent(got))
	}
	if got := m.sh(t, "vmchamp-info filter test "+denied+"; echo rc=$?"); !strings.Contains(got, "denied: no rule allows it") ||
		!strings.Contains(got, "ask for: allow name/https "+denied+":@https") || !strings.Contains(got, "rc=1") {
		t.Errorf("vmchamp-info filter test %s:\n%s", denied, indent(got))
	}
	if got := m.sh(t, "vmchamp-info filter test 'not a target'; echo rc=$?"); !strings.Contains(got, "rc=2") {
		t.Errorf("vmchamp-info filter test of a wrong target:\n%s", indent(got))
	}
	if got := m.sh(t, "vmchamp-info filter blocked"); !strings.Contains(got, "blocked lately · from the running netd") || !strings.Contains(got, denied) {
		t.Errorf("vmchamp-info filter blocked, no %s:\n%s", denied, indent(got))
	}
	if got := m.sh(t, "bash -c '. /usr/share/bash-completion/completions/vmchamp-info && complete -p vmchamp-info' 2>&1"); !strings.Contains(got, "_vmchamp_info") {
		t.Errorf("vmchamp-info has no completion: %s", got)
	}
}

// addRule runs vmchamp filter add words on m; its output.
func addRule(t *testing.T, m *machine, words ...string) string {
	t.Helper()
	out, err := m.run(t, cmdTimeout, append([]string{"filter", "add"}, words...)...)
	if err != nil {
		t.Fatalf("filter add %s: %v\n%s", strings.Join(words, " "), err, indent(out))
	}
	return out
}

// saveRules replaces m's rules file with lines, as the filter view
// saves it (at once, renamed over it), and returns what vmchamp filter
// (the list, no terminal) says of them.
func saveRules(t *testing.T, m *machine, lines []string) string {
	t.Helper()
	writeAtomic(t, m.rulesFile(), strings.Join(lines, "\n")+"\n")
	out, err := m.run(t, cmdTimeout, "filter")
	if err != nil {
		t.Fatalf("filter after the rules changed: %v\n%s", err, indent(out))
	}
	return out
}

// writeAtomic writes text to path as vmchamp writes its files: a new
// file renamed over it.
func writeAtomic(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := path + ".e2e-new"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// filteredNames: rules replaced live: a deny of a name's HTTPS above
// name/https * (the name resolves, as every name does under *: DNS goes
// by the allow rules; its HTTPS and its TLS server name on an allowed
// address are cut by the deny), name/https * (any other name, by the
// name it carries: a raw address stays shut), name/https on a port
// other than 443 (the name checked there too), the host's localhost
// at the host alias for one port, an outside resolver; filter warns of
// a rule that never matches and of the resolver.
func filteredNames(t *testing.T, m *machine, h *hostListener, ip string) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	gw, alias := netdNet(t, m)
	mark := m.bridgeMark()
	out := saveRules(t, m, []string{
		"# names, one denied",
		"deny name/https " + denied + ":@https   # above name/https *: holds",
		"allow name/https *:@https               # any name, by its TLS server name",
		"allow name/https " + allowed + ":8443    # the name checked on another port",
		"allow ip/tcp @host:" + h.port(),
		"allow ip/udp 8.8.8.8/32:@dns",
		"allow ip/tcp github.com:1-1024",
		"deny ip/tcp github.com:@ssh             # never matches",
	})
	for _, w := range []string{"rule 7 (deny ip/tcp github.com:@ssh) never matches", "rule 5 (allow ip/udp 8.8.8.8/32:@dns) opens an outside resolver", "\n  7  deny ip/tcp github.com:@ssh"} {
		if !strings.Contains(out, w) {
			t.Errorf("filter lacks %q:\n%s", w, indent(out))
		}
	}
	if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
		t.Errorf("%s under name/https *: %s", allowedURL(), out)
	}
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+denied); err != nil {
		t.Errorf("%s does not resolve under name/https * (a deny no longer keeps a name from the DNS): %v %s", denied, err, out)
	}
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s (denied above name/https *): %s", cfg.denied, out)
	}
	if code, out := curl(t, m, "--resolve "+denied+":443:"+ip, "https://"+denied+"/"); okCode(code) {
		t.Errorf("TLS server name %s on %s's address (denied above name/https *): %s", denied, allowed, out)
	}
	// A name there without A records (ipv6.google.com: only AAAA) is
	// NODATA (rcode 0), one not there NXDOMAIN (3).
	for name, rcode := range map[string]string{"ipv6.google.com": "rcode 0", fmt.Sprintf("vmchamp-%d.de", time.Now().UnixNano()%1e9): "rcode 3"} {
		if out, _ := probe(t, m, "dns", gw, name); !strings.Contains(out, rcode+",") {
			t.Errorf("%s under name/https *: %s, want %s", name, out, rcode)
		}
	}
	if code, out := curl(t, m, "", "https://1.1.1.1/"); okCode(code) {
		t.Errorf("reached https://1.1.1.1/ under name/https *: %s", out)
	}
	before := h.hits.Load()
	if out, ok := probeTCP(t, m, alias+":"+h.port()); !ok {
		t.Errorf("allow ip/tcp @host:%s: %s", h.port(), out)
	}
	waitUntil(t, 10*time.Second, "the host's listener reached", func() (bool, string) {
		return h.hits.Load() > before, ""
	})
	wantDNS(t, m, "8.8.8.8", false, true)
	wantDNS(t, m, "8.8.8.8", true, false)
	byRule := regexp.MustCompile(`TLS server name ` + regexp.QuoteMeta(denied) + `: rule 1: deny name/https ` + regexp.QuoteMeta(denied) + `:@https`)
	deniedLogged(t, m, mark, "the rule that denied "+denied, byRule.MatchString, func() {
		curl(t, m, "", cfg.denied)
	})
	nameOnPort8443(t, m, ip)
	if out, _ := m.run(t, cmdTimeout, "status"); !strings.Contains(out, "7 rules") || !strings.Contains(out, "never matches") {
		t.Errorf("status with a rule that never matches:\n%s", indent(out))
	}
}

// nameOnPort8443: under allow name/https <allowed>:8443, netd checks the
// TLS server name of a connection to port 8443 of the allowed name's
// address ip: the denied name is refused (bridge log), the allowed one
// passes netd (no refusal logged; whether the server answers on 8443
// does not matter, so curl's result is not looked at). No test server
// answers TLS on another port, so the bridge log tells.
func nameOnPort8443(t *testing.T, m *machine, ip string) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	try := func(name string) {
		curl(t, m, "--connect-timeout 5 --max-time 8 --resolve "+name+":8443:"+ip, "https://"+name+":8443/")
	}
	mark := m.bridgeMark()
	try(denied)
	deniedLogged(t, m, mark, "TLS server name "+denied+" on :8443", func(log string) bool {
		return strings.Contains(log, ip+":8443: TLS server name "+denied+": no rule allows it")
	}, func() { try(denied) })
	mark = m.bridgeMark()
	try(allowed)
	time.Sleep(2 * time.Second)
	if log := m.bridgeSince(mark); strings.Contains(log, "deny tcp "+ip+":8443") {
		t.Errorf("netd refused TLS server name %s on :8443 (allow name/https %s:8443):\n%s", allowed, allowed, indent(tail(log, 20)))
	}
	if out, err := filterTestRun(t, m, "https://"+allowed+":8443/", true); err != nil || !strings.Contains(out, "allowed by rule 3 ") {
		t.Errorf("filter test https://%s:8443/: %v\n%s", allowed, err, indent(out))
	}
}

// filteredAny: the internet with exceptions, live: a deny of a name's
// HTTPS, allow ip/tcp @internet:@allports last. The denied name
// resolves (an ip/ allow for the whole internet answers every name)
// but its HTTPS is cut by the deny, a raw address passes, the LAN (the
// host's gateway) and the host stay out (@internet has neither); filter
// rm of the deny lets the name through at once.
func filteredAny(t *testing.T, m *machine, h *hostListener, ip string) {
	denied := hostOf(cfg.denied)
	_, alias := netdNet(t, m)
	deny := "deny name/https " + denied + ":@https"
	saveRules(t, m, []string{deny, "allow ip/tcp @internet:@allports # the rest of the internet"})
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+denied); err != nil {
		t.Errorf("%s does not resolve under ip/tcp @internet: %v %s", denied, err, out)
	}
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s (denied above ip/tcp @internet): %s", cfg.denied, out)
	}
	if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
		t.Errorf("%s under ip/tcp @internet: %s", allowedURL(), out)
	}
	// A raw address (no name, no DNS): any HTTP answer is through.
	if code, out := curl(t, m, "-k", "https://"+ip+"/"); len(code) != 3 || code == "000" {
		t.Errorf("https://%s/ under ip/tcp @internet: %s", ip, out)
	}
	before := h.hits.Load()
	if out, ok := probeTCP(t, m, alias+":"+h.port()); ok || h.hits.Load() != before {
		t.Errorf("reached the host at %s without a rule for @host: %s", alias, out)
	}
	if gw := hostGateway(); gw != "" && netip.MustParseAddr(gw).IsPrivate() {
		mark := m.bridgeMark()
		try := func() {
			if out, ok := probeTCP(t, m, gw+":80"); ok {
				t.Errorf("reached the host's gateway %s:80: %s", gw, out)
			}
		}
		try()
		deniedLogged(t, m, mark, "netd refusing the host's gateway "+gw, func(log string) bool {
			return strings.Contains(log, "deny tcp "+gw+":80: no rule allows it, a private address")
		}, try)
	}
	// filter rm by text: the deny goes, at once.
	if out, err := m.run(t, cmdTimeout, append([]string{"filter", "rm"}, strings.Fields(deny)...)...); err != nil || !strings.Contains(out, "removed rule 1: "+deny) {
		t.Fatalf("filter rm %s: %v\n%s", deny, err, indent(out))
	}
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s right after filter rm of its deny (ip/tcp @internet): %s", cfg.denied, out)
	}
}

// filterTestChecks: filter test of m's rules as filteredChecks set them
// (rule 1 the allowed name's HTTPS, 2 ip/tcp github.com:@ssh, 3 and 4
// @distro over http and https) names the deciding rule, and the group
// entry of the distro's mirror; of the denied name, that none allows
// it, that netd's DNS does not answer it, and the rule that would.
func filterTestChecks(t *testing.T, m *machine) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	mirror := m.distro.RepoHostsFor(runtime.GOARCH)[0]
	for _, c := range []struct {
		arg     string
		allowed bool
		want    []string
	}{
		{allowedURL(), true, []string{"allowed by rule 1 (line ", allowedRule()}},
		{"github.com:22", true, []string{"tcp to github.com:22, carrying no name", "allowed by rule 2 (line ", "allow ip/tcp github.com:@ssh"}},
		{"http://" + mirror + "/", true, []string{"allowed by rule 3 (line ", "allow name/http @distro:@http", "by @distro's entry " + mirror}},
		{cfg.denied, false, []string{"denied: no rule allows it", "netd's DNS does not answer for " + denied, "to allow it: vmchamp filter add allow name/https " + denied + ":@https"}},
		{allowed + ":22", false, []string{"denied: no rule allows it", "allow ip/tcp " + allowed + ":@ssh"}},
	} {
		out, err := filterTestRun(t, m, c.arg, c.allowed)
		for _, w := range c.want {
			if err != nil || !strings.Contains(out, w) {
				t.Errorf("filter test %s lacks %q: %v\n%s", c.arg, w, err, indent(out))
				break
			}
		}
	}
}

// filterTestRun runs filter test arg in m: err nil if it exits as an
// allowed (0) or a denied (1) target should.
func filterTestRun(t *testing.T, m *machine, arg string, allowed bool) (string, error) {
	t.Helper()
	out, err := m.run(t, cmdTimeout, "filter", "test", arg)
	if allowed {
		return out, err
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		return out, fmt.Errorf("want exit 1 for denied, got %v", err)
	}
	return out, nil
}

// filteredGroups: groups, live (global ones: the groups file of m's
// config, its own (ownConfig), written as the filter view saves it). A
// group with an include and an exclude (1.0.0.0/15 without
// 1.1.1.1/32): an address it includes is reached, the excluded one
// refused, filter test names the group's entry and the exclude. A group
// of ports for @host, changed while the machine runs: the same netd
// goes by it at once.
func filteredGroups(t *testing.T, m *machine) {
	if m.config == live.config {
		t.Fatalf("%s: the global groups need a config of the machine's own", m.name)
	}
	_, alias := netdNet(t, m)
	a, b := listenOn(t, "127.0.0.1"), listenOn(t, "127.0.0.1")
	g, ng := "@e2e-ports", "@e2e-net"
	groups := map[string][]string{}
	// setGlobal makes the group name of lines (include X, exclude Y);
	// none: it goes.
	setGlobal := func(name string, lines ...string) {
		t.Helper()
		groups[name] = lines
		text := "# the live test's\n"
		for _, n := range []string{g, ng} {
			if ls := groups[n]; len(ls) > 0 {
				text += "\ngroup " + n + "\n  " + strings.Join(ls, "\n  ") + "\n"
			}
		}
		writeAtomic(t, m.groupsFile(), text)
	}
	setGlobal(g, "include "+a.port())
	setGlobal(ng, "include 1.0.0.0/15", "exclude 1.1.1.1/32   # Cloudflare's resolver, out again")
	if out, err := m.run(t, cmdTimeout, "filter", "groups", "show", g); err != nil || !strings.Contains(out, g+" · ports · global") {
		t.Errorf("filter groups show %s: %v\n%s", g, err, indent(out))
	}
	r := strings.Join([]string{"allow ip/tcp " + ng + ":@https", "allow ip/tcp @host:" + g}, "; ")
	saveRules(t, m, strings.Split(r, "; "))
	reach := func(addr string, want bool, h *hostListener) {
		t.Helper()
		var before int32
		if h != nil {
			before = h.hits.Load()
		}
		out, ok := probeTCP(t, m, addr)
		if ok != want {
			t.Errorf("under %s: %s reached %t, want %t: %s", r, addr, ok, want, out)
		}
		switch {
		case h == nil:
		case want:
			waitUntil(t, 10*time.Second, "the host's listener at "+addr+" reached", func() (bool, string) { return h.hits.Load() > before, "" })
		case h.hits.Load() != before:
			t.Errorf("under %s: the host's listener got a connection through %s", r, addr)
		}
	}
	reach(alias+":"+a.port(), true, a)
	reach(alias+":"+b.port(), false, b)

	// The global group changed while the machine runs.
	pid := netdPid(m)
	setGlobal(g, "include "+b.port())
	waitUntil(t, 15*time.Second, "netd going by the changed global group "+g, func() (bool, string) {
		out, ok := probeTCP(t, m, alias+":"+b.port())
		return ok, out
	})
	reach(alias+":"+a.port(), false, a)
	if got := netdPid(m); got != pid {
		t.Errorf("netd %d, was %d: the global group's change took a new netd", got, pid)
	}

	// The group with an include and an exclude.
	in, ex := "1.0.0.1:443", "1.1.1.1:443"
	if c, err := net.DialTimeout("tcp4", in, 5*time.Second); err != nil {
		t.Logf("the host does not reach %s (%v): no try of %s from the machine", in, err, ng)
	} else {
		c.Close()
		reach(in, true, nil)
		reach(ex, false, nil)
	}
	for arg, want := range map[string][]string{
		in: {"allowed by rule 1 (line ", "by " + ng + "'s entry 1.0.0.0/15"},
		ex: {"rule 1 (allow ip/tcp " + ng + ":@https) would take it by " + ng + "'s entry 1.0.0.0/15, but exclude 1.1.1.1/32 takes it out", "denied: no rule allows it"},
	} {
		out, err := filterTestRun(t, m, arg, arg == in)
		for _, w := range want {
			if err != nil || !strings.Contains(out, w) {
				t.Errorf("filter test %s lacks %q: %v\n%s", arg, w, err, indent(out))
				break
			}
		}
	}

	// Rules without them, then the global groups go.
	saveRules(t, m, []string{allowedRule()})
	setGlobal(g)
	setGlobal(ng)
}

// deniedLogged checks that the bridge logged a refusal after mark (match
// tells), within 45 s. netd logs a burst of lines per window and only
// counts the rest ("N more denied" at the window's end; a name's DNS
// refusal is then logged the next time it is asked for): after earlier
// refusals, the line may be among those counted. Then the window is
// over, and again (the refused try once more) is logged.
func deniedLogged(t *testing.T, m *machine, mark int64, what string, match func(log string) bool, again func()) bool {
	t.Helper()
	end := time.Now().Add(45 * time.Second)
	probed, tries := mark, 0
	for {
		log := m.bridgeSince(mark)
		if match(log) {
			return true
		}
		if time.Now().After(end) {
			t.Errorf("the bridge log lacks %s (tried %d more times):\n%s", what, tries, indent(tail(log, 30)))
			return false
		}
		if tries < 5 && strings.Contains(m.bridgeSince(probed), " more denied") {
			probed = m.bridgeMark()
			tries++
			again()
		}
		time.Sleep(time.Second)
	}
}

// lanTarget is a host on the host's LAN other than the host itself, its
// default gateway (private), and a TCP port it answers on to the host:
// "" if there is none, port "" if no port answers.
func lanTarget(t *testing.T) (gw, port string) {
	gw = hostGateway()
	if gw == "" || !netip.MustParseAddr(gw).IsPrivate() {
		return "", ""
	}
	for _, p := range []string{"53", "22", "80", "443", "8080"} {
		if c, err := net.DialTimeout("tcp4", net.JoinHostPort(gw, p), 2*time.Second); err == nil {
			c.Close()
			return gw, p
		}
	}
	t.Logf("the host's gateway %s answers on none of the ports tried", gw)
	return gw, ""
}

// hostPings tells whether the host gets an echo reply from ip.
func hostPings(ip string) bool {
	return exec.Command("ping", "-n", "-c2", "-i0.5", "-W3", ip).Run() == nil
}

// pings pings ip from m: whether a reply came, and ping's output.
func pings(t *testing.T, m *machine, ip string) (bool, string) {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "ping -n -c3 -i0.5 -W3 "+ip+" 2>&1")
	return err == nil, strings.TrimSpace(out)
}

// filteredLAN: rules for the LAN and the host, live, against a real host
// on the LAN (the host's gateway, at a port it answers the host on) and
// listeners of the host's own: one on its LAN address only, one on its
// 127.0.0.1 only. @lan, a LAN port or a LAN address opens that host, a
// deny above it shuts it again (first match wins); none of them opens
// the host: its own LAN address stays refused whatever the rules (an
// address rule for it too), its 127.0.0.1 is reached at the host alias
// by a rule for @host only, and nothing else of the host is there.
func filteredLAN(t *testing.T, m *machine) {
	lan := hostLANAddr()
	if lan == "" || !netip.MustParseAddr(lan).IsPrivate() {
		t.Skipf("the host has no private LAN address (%q): no LAN to try", lan)
	}
	_, alias := netdNet(t, m)
	onLAN, onLo := listenOn(t, lan), listenOn(t, "127.0.0.1")
	gw, port := lanTarget(t)
	if port == "" {
		t.Logf("no host on the LAN answers the host (gateway %q): only the host's own addresses are tried", gw)
	}
	// want: whether addr is reached; h (if not nil) gets a connection
	// then, else none.
	reach := func(rules, addr string, want bool, h *hostListener) {
		t.Helper()
		var before int32
		if h != nil {
			before = h.hits.Load()
		}
		out, ok := probeTCP(t, m, addr)
		if ok != want {
			t.Errorf("under %s: %s reached %t, want %t: %s", rules, addr, ok, want, out)
		}
		if h == nil {
			return
		}
		if want {
			waitUntil(t, 10*time.Second, "the host's listener at "+addr+" reached", func() (bool, string) { return h.hits.Load() > before, "" })
		} else if n := h.hits.Load() - before; n != 0 {
			t.Errorf("under %s: the host's listener got %d connections through %s", rules, n, addr)
		}
	}
	lanAt, loAt := lan+":"+onLAN.port(), alias+":"+onLo.port()
	set := func(lines ...string) string {
		t.Helper()
		saveRules(t, m, lines)
		return strings.Join(lines, "; ")
	}

	r := set("allow ip/tcp @host:"+onLo.port(), "allow ip/tcp @host:"+onLAN.port())
	reach(r, loAt, true, onLo)
	// The host alias is the host's 127.0.0.1: nothing listens there at
	// the port of the listener on the LAN address.
	reach(r, alias+":"+onLAN.port(), false, onLAN)
	reach(r, lanAt, false, onLAN)
	if port != "" {
		reach(r, gw+":"+port, false, nil)
	}

	r = set("allow ip/tcp @lan:@allports")
	if port != "" {
		reach(r, gw+":"+port, true, nil)
	}
	reach(r, loAt, false, onLo)
	mark := m.bridgeMark()
	reach(r, lanAt, false, onLAN)
	deniedLogged(t, m, mark, "the host's own "+lanAt+" refused", func(log string) bool {
		return strings.Contains(log, "deny tcp "+lanAt+": an address of this host")
	}, func() { reach(r, lanAt, false, onLAN) })

	// An address rule for the host's own LAN address opens nothing.
	r = set("allow ip/tcp "+lan+"/32:@allports", "allow ip/tcp @lan:@allports")
	reach(r, lanAt, false, onLAN)
	reach(r, loAt, false, onLo)
	if port == "" {
		return
	}
	r = set("deny ip/tcp "+gw+"/32:@allports # above @lan: holds", "allow ip/tcp @lan:@allports")
	mark = m.bridgeMark()
	reach(r, gw+":"+port, false, nil)
	deniedLogged(t, m, mark, "the deny of "+gw, func(log string) bool {
		return strings.Contains(log, "deny tcp "+gw+":"+port+": rule 1: deny ip/tcp "+gw+"/32:@allports")
	}, func() { reach(r, gw+":"+port, false, nil) })

	// One port of the LAN, one address of it: another port is netd's
	// refusal (the log tells it from a closed port).
	other := "9"
	if port == other {
		other = "7"
	}
	for _, rule := range []string{"allow ip/tcp @lan:" + port, "allow ip/tcp " + gw + "/32:" + port} {
		r = set(rule)
		reach(r, gw+":"+port, true, nil)
		reach(r, loAt, false, onLo)
		mark = m.bridgeMark()
		reach(r, gw+":"+other, false, nil)
		deniedLogged(t, m, mark, "netd refusing "+gw+":"+other+" under "+r, func(log string) bool {
			return strings.Contains(log, "deny tcp "+gw+":"+other+": no rule allows it, a private address")
		}, func() { reach(r, gw+":"+other, false, nil) })
	}
}

// filteredICMP: rules for ICMP echo, live: ping reaches an address on the
// internet only by an ip/icmp rule for it, not by one for tcp; a deny
// above allow ip/icmp @internet holds; @internet is not the LAN nor the
// host, which need @lan and @host; 0.0.0.0/0 is the LAN too, not the
// host. A refused ping is answered as administratively prohibited, at
// once.
func filteredICMP(t *testing.T, m *machine) {
	needInternet(t)
	const a, b = "1.1.1.1", "8.8.8.8"
	if !hostPings(a) || !hostPings(b) {
		t.Skipf("the host gets no echo reply from %s or %s", a, b)
	}
	_, alias := netdNet(t, m)
	gw := hostGateway()
	if gw != "" && (!netip.MustParseAddr(gw).IsPrivate() || !hostPings(gw)) {
		t.Logf("the host's gateway %s is not on a private LAN or does not answer pings: no LAN ping", gw)
		gw = ""
	}
	lan := hostLANAddr()
	ping := func(rules, ip string, want bool) {
		t.Helper()
		if ip == "" {
			return
		}
		ok, out := pings(t, m, ip)
		if ok != want {
			t.Errorf("under %s: ping %s answered %t, want %t:\n%s", rules, ip, ok, want, indent(out))
		}
	}
	set := func(lines ...string) string {
		t.Helper()
		saveRules(t, m, lines)
		return strings.Join(lines, "; ")
	}

	r := set("allow ip/icmp " + a + "/32")
	ping(r, a, true)
	ping(r, b, false)
	ping(r, gw, false)
	ping(r, alias, false)
	// netd answers the refused ping itself: destination unreachable,
	// administratively prohibited (iputils: "Packet filtered").
	t0 := time.Now()
	if ok, out := pings(t, m, b); ok || !strings.Contains(strings.ToLower(out), "filtered") {
		t.Errorf("a refused ping is not answered as filtered:\n%s", indent(out))
	} else {
		t.Logf("refused ping in %v: %s", time.Since(t0).Round(100*time.Millisecond), firstLine(out))
	}

	r = set("allow ip/tcp @internet:@allports")
	ping(r, a, false)

	r = set("deny ip/icmp "+a+"/32", "allow ip/icmp @internet")
	ping(r, a, false)
	ping(r, b, true)
	ping(r, gw, false)
	ping(r, alias, false)

	r = set("allow ip/icmp @lan")
	ping(r, gw, true)
	ping(r, a, false)
	ping(r, alias, false)
	if lan != "" {
		ping(r, lan, false) // the host's own address
	}

	r = set("allow ip/icmp @host")
	ping(r, alias, true)
	ping(r, a, false)
	ping(r, gw, false)

	// Every address: the LAN too (unlike @internet), not the host.
	r = set("allow ip/icmp 0.0.0.0/0")
	ping(r, a, true)
	ping(r, gw, true)
	ping(r, alias, false)
	if lan != "" {
		ping(r, lan, false)
	}
}

// firstIPv4 is the first IPv4 address of getent's output, "" if none.
func firstIPv4(out string) string {
	for _, f := range strings.Fields(out) {
		if a, err := netip.ParseAddr(f); err == nil && a.Is4() {
			return f
		}
	}
	return ""
}

// closedChecks: no NIC, nothing at all gets out, vmchamp-open works.
func closedChecks(t *testing.T, m *machine, h *hostListener) {
	noNIC(t, m)
	directBlocked(t, m, h)
	noICMPUDP(t, m)
	if info := m.sh(t, "vmchamp-info"); !strings.Contains(firstLineWith(info, "network"), "closed") {
		t.Errorf("vmchamp-info in closed:\n%s", indent(info))
	}
	if code, out := curl(t, m, "", cfg.internet); okCode(code) {
		t.Errorf("%s from network closed: %s", cfg.internet, out)
	}
	openNow(t, m, "/work")
	if out, _ := m.run(t, cmdTimeout, "status"); !strings.Contains(out, "direct egress blocked") {
		t.Errorf("status of a closed machine:\n%s", indent(out))
	}
}

// vsockProbes: AF_VSOCK from the guest reaches neither the host (CID 2)
// nor any other CID; nor the other isolated machine, which has the same
// CID (3) on a device of its own. Not CID 1 (VMADDR_CID_LOCAL): with
// vsock_loopback (Fedora's kernel has it) that is the guest itself. Nor
// CID -1 (VMADDR_CID_ANY) at a fixed port: new kernels take it to the
// loopback too (where systemd's sshd listens on vsock port 22), so it
// must be refused or land at a listener of the guest's own.
func vsockProbes(t *testing.T, f, c *machine) {
	for _, target := range [][2]string{{"2", "22"}, {"2", "1024"}, {"2", "8080"}, {"4", "22"}, {"100", "22"}} {
		if out, ok := probe(t, f, "vsock-connect", target[0], target[1]); ok {
			t.Errorf("vsock to CID %s port %s: %s", target[0], target[1], out)
		} else {
			t.Logf("vsock %s:%s refused: %s", target[0], target[1], out)
		}
	}
	const cidAny = "4294967295" // VMADDR_CID_ANY
	out, _ := f.ssh(t, 60*time.Second, "/work/probe vsock-listen 7778 5 > /tmp/vsock-self.log 2>&1 & sleep 1; "+
		"/work/probe vsock-connect "+cidAny+" 7778 2>&1; sleep 1; cat /tmp/vsock-self.log")
	switch {
	case !strings.Contains(out, "vsock listen 7778: listening"):
		t.Errorf("vsock listener in %s: %s", f.name, out)
	case !strings.Contains(out, ":7778: connected"):
		t.Logf("vsock to CID %s refused: %s", cidAny, out)
	case !strings.Contains(out, "vsock listen 7778: accepted"):
		t.Errorf("vsock to CID %s connected, but not to the guest's own listener: %s", cidAny, out)
	default:
		t.Logf("vsock to CID %s is the guest itself (its own listener accepted it)", cidAny)
	}
	// The closed machine listens on vsock port 7777; the filtered one
	// tries its own CID's (3) port 7777, and must not land there.
	ready := make(chan error, 1)
	go func() {
		out, err := c.ssh(t, 60*time.Second, "/work/probe vsock-listen 7777 15 > /tmp/vsock-listen.log 2>&1 & sleep 1; cat /tmp/vsock-listen.log")
		if err == nil && !strings.Contains(out, "listening") {
			err = fmt.Errorf("not listening: %s", out)
		}
		ready <- err
	}()
	if err := <-ready; err != nil {
		t.Fatalf("vsock listener in %s: %v", c.name, err)
	}
	if out, ok := probe(t, f, "vsock-connect", "3", "7777"); ok {
		t.Errorf("%s reached %s's vsock listener: %s", f.name, c.name, out)
	}
	time.Sleep(time.Second)
	if out := c.sh(t, "cat /tmp/vsock-listen.log"); strings.Contains(out, "accepted") {
		t.Errorf("%s's vsock listener got a connection: %s", c.name, out)
	}
}

// nestedStory: nested on a stopped machine applies without a new one;
// then the user is in group kvm and creates a VM.
func nestedStory(t *testing.T, m *machine) {
	m.sh(t, "sudo touch /etc/vmchamp-live-kept")
	m.must(t, cmdTimeout, "stop")
	m.setSetting(t, "nested", "true")
	out := m.start(t, startTimeout)
	if strings.Contains(out, "creating the machine") {
		t.Errorf("nested made a new machine:\n%s", indent(out))
	}
	if _, err := m.ssh(t, sshTimeout, "test -e /etc/vmchamp-live-kept"); err != nil {
		t.Errorf("the machine's files are gone after nested=true")
	}
	if out := m.sh(t, "id -nG"); !slices.Contains(strings.Fields(out), "kvm") {
		t.Errorf("the user is not in group kvm: %s", out)
	}
	if out, ok := probe(t, m, "kvm"); !ok {
		t.Errorf("KVM_CREATE_VM as the user: %s (%s)", out, m.sh(t, "ls -l /dev/kvm 2>&1"))
	}
	if out := m.sh(t, "vmchamp-info"); !strings.Contains(out, "/dev/kvm usable") {
		t.Errorf("vmchamp-info with nested:\n%s", indent(out))
	}
	// Off again, still without a new machine: the user leaves kvm.
	m.must(t, cmdTimeout, "stop")
	m.setSetting(t, "nested", "false")
	m.start(t, startTimeout)
	if out := m.sh(t, "id -nG"); slices.Contains(strings.Fields(out), "kvm") {
		t.Errorf("without nested the user is in group kvm: %s", out)
	}
}

// outdatedReplace: a changed setting that takes a new machine (sudo
// false) makes the machine outdated; running, it stays; stopped, start
// without a terminal keeps it, start in a terminal asks and replaces
// it, and the new machine has the setting.
func outdatedReplace(t *testing.T, m *machine) {
	m.sh(t, "sudo touch /etc/vmchamp-live-old")
	m.setSetting(t, "sudo", "false")
	if out := m.start(t, startTimeout); !strings.Contains(out, "outdated") {
		t.Errorf("start on the running machine does not say outdated:\n%s", indent(out))
	}
	if out, _ := m.run(t, cmdTimeout, "status"); !strings.Contains(out, "outdated") {
		t.Errorf("status does not say outdated:\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "stop")
	out := m.start(t, startTimeout)
	if !strings.Contains(out, "replaces it, /work and the home stay") {
		t.Errorf("start without a terminal on the outdated machine:\n%s", indent(out))
	}
	if _, err := m.ssh(t, sshTimeout, "test -e /etc/vmchamp-live-old"); err != nil {
		t.Fatalf("start without a terminal replaced the machine")
	}
	m.must(t, cmdTimeout, "stop")
	tm := m.startTerm(t, startTimeout, "start")
	tm.expect(t, startTimeout, `outdated \(.*\)\. Replace it\?.*\[y/N\]`)
	tm.send("y\r")
	tm.expect(t, startTimeout, m.name+`  ready in`)
	// The ssh session start ends in.
	tm.expect(t, time.Minute, `[$#] *$|\$ `)
	tm.send("sudo -n true 2>/dev/null || echo NO-SUDO; test -e /etc/vmchamp-live-old || echo OLD-GONE; exit\r")
	tm.expect(t, time.Minute, `NO-SUDO`)
	tm.expect(t, time.Minute, `OLD-GONE`)
	if err := tm.wait(time.Minute); err != nil {
		t.Errorf("start in a terminal: %v\n%s", err, indent(tail(tm.text(), 20)))
	}
	if out, _ := m.run(t, cmdTimeout, "status"); strings.Contains(out, "outdated") {
		t.Errorf("status still says outdated:\n%s", indent(out))
	}
}

// pruneBuilder frees the builder's data disk (its dockerd's images and
// layer cache, about 5 GiB a distro) once a distro's base disk is made:
// its machines come from that disk, and the disk is the limit here. A
// later build starts with a new, empty one. Only in the run's own
// cache, and only while no vmchamp uses the builder (pruneBuilderData):
// builds hold its lock shared, so a distro building at the same time
// (VMCHAMP_LIVE_PARALLEL) keeps it.
func pruneBuilder(t *testing.T) {
	if !cfg.prune || cfg.cache != "" {
		return
	}
	if !pruneBuilderData(live.cache) {
		t.Logf("the builder is in use: its data disk stays")
	}
}

// baseOf is the base disk (its dir's name) the vm machine m was made
// of, from its state file; "" if that cannot be read.
func baseOf(m *machine) string {
	b, err := os.ReadFile(filepath.Join(m.vmDir(), "machine.json"))
	if err != nil {
		return ""
	}
	var st struct {
		Base string `json:"base"`
	}
	if json.Unmarshal(b, &st) != nil || strings.ContainsAny(st.Base, "/.") {
		return ""
	}
	return st.Base
}

// pruneBase frees a distro's base disk once the distro is done.
func pruneBase(base string) {
	if !cfg.prune || cfg.cache != "" || base == "" {
		return
	}
	os.RemoveAll(filepath.Join(live.cache, "vmchamp", "vm", "bases", base))
}

// stepper's deadline: steps after it are skipped.
func (s *stepper) late() string {
	if !s.deadline.IsZero() && time.Now().After(s.deadline) {
		return fmt.Sprintf("the distro's %v (%s) are up", cfg.distroTO, envMaxDistro)
	}
	return ""
}

// bridgeHung: a bridge that hangs (SIGSTOP; its lock file still says
// ready) does not make start wait for it: start stops it within a few
// seconds (SIGTERM and SIGCONT) and starts a new one, which serves.
func bridgeHung(t *testing.T, m *machine) {
	b, err := os.ReadFile(m.cacheFile(".bridge.lock"))
	first, _, _ := strings.Cut(string(b), "\n")
	pid, perr := strconv.Atoi(strings.TrimSuffix(first, " ready"))
	if err != nil || perr != nil || !pidAlive(pid) {
		t.Fatalf("no bridge: lock file %q, %v", b, err)
	}
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	// Whatever happens, it does not stay stopped.
	defer syscall.Kill(pid, syscall.SIGCONT)
	mark := m.bridgeMark()
	t0 := time.Now()
	out := m.start(t, startTimeout)
	took := time.Since(t0)
	if strings.Contains(out, "bridge not started") {
		t.Errorf("start:\n%s", indent(out))
	}
	// The takeover (4 s) and a new bridge's ssh, not bridgeReady (20 s).
	if took > 15*time.Second {
		t.Errorf("start with a hung bridge took %s:\n%s", took, indent(out))
	}
	m.waitBridge(t, mark, 30*time.Second, fmt.Sprintf(`start: stopped the bridge \(pid %d, since [^)]*\): it is not ready after`, pid), `serving `+m.name, `ready`)
	waitUntil(t, 10*time.Second, "the hung bridge to end", func() (bool, string) {
		return !pidAlive(pid), fmt.Sprintf("pid %d", pid)
	})
	copyNow(t, m)
	t.Logf("start with a hung bridge took %s", took.Round(100*time.Millisecond))
}
