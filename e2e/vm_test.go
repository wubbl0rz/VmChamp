//go:build e2e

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

// TestVM is the vm backend's story per distro: the base, then machines of
// every network mode. Guest checks run on every distro, host-side checks
// (commands, bridge, netd rules, vsockd, forwards) on hostSideDistro only.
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

// vmDistro: the internet machine builds the base, then the other network
// modes' stories run beside it.
func vmDistro(t *testing.T, d *plan.Distro, base *string) {
	host := d == hostSideDistro()
	main := newMachine(t, machineOpts{backend: "vm", distro: d, role: "main", network: "internet"})
	installProbe(t, main)
	deadline := time.Now().Add(cfg.distroTO)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("build-and-start", func(t *testing.T) {
		// Base disks already there (kept cache, earlier tests like TestBridgeAudit).
		had := baseDisks(live.cache)
		stamps := map[string]string{}
		for disk := range had {
			stamps[disk] = baseStamp(disk)
		}
		t0 := time.Now()
		out := main.start(t, buildTimeout)
		// Wall clock: distros at once show whether their builds overlap.
		t.Logf("%s: first start %s → %s", d.Name, t0.Format("15:04:05"), time.Now().Format("15:04:05"))
		*base = baseOf(main)
		if had[*base] {
			// No build, no new disk: its record and its dir as before.
			if now := baseStamp(*base); now != stamps[*base] {
				t.Errorf("the base disk was there, but the start built or made it again (%s → %s):\n%s", stamps[*base], now, indent(out))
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
			t.Run("kernel", func(t *testing.T) {
				t.Parallel()
				kernelStory(t, d, deadline, host || os.Getenv(envFallback) == "1")
			})
		}
	})
}

// builtInBuilder: a new base disk (made by whichever start of the run) was
// built in the builder, never on the host's engine.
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

// baseStamp changes when disk is built or made again (build time, root.raw inode and ctime).
func baseStamp(disk string) string {
	b, _ := baseRecord(disk)
	var st syscall.Stat_t
	if err := syscall.Stat(filepath.Join(live.cache, "vmchamp", "vm", "bases", disk, "root.raw"), &st); err != nil {
		return b.Built + " (no root.raw)"
	}
	return fmt.Sprintf("%s · root.raw inode %d ctime %d", b.Built, st.Ino, statCtime(&st))
}

// baseRecord is disk's entry in vmchamp-bases.json, of any engine.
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
	// Human views: only that they work; content is checked via unattended status.
	out := writesNothing(t, m, "status")
	wantWords(t, "status", out, m.name, "running")
	out = writesNothing(t, m, "status", "--verbose")
	wantWords(t, "status --verbose (the disk use)", out, "disk")
	// Exit may be 1 for host problems; the report is what counts.
	out, _ = m.run(t, cmdTimeout, "self", "status", "--verbose")
	wantWords(t, "self status --verbose", out, "qemu", "virtiofsd", "vhost-device-vsock")
	writesNothing(t, m, "ls")
	if l, ok := lsEntry(t, m); !ok || l.State != "running" || l.Backend != "vm" {
		t.Errorf("unattended ls: %s %+v, want running on vm", m.name, l)
	}
	writesNothing(t, m, "logs")
	writesNothing(t, m, "status", "--ssh-config")
	checkState(t, m, parseState(t, m, writesNothing(t, m, "unattended", "status")))
}

// lsMachine is a machine of vmchamp unattended ls.
type lsMachine struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Backend string `json:"backend"`
}

// lsEntry is m in vmchamp unattended ls; ok false if it is not listed.
func lsEntry(t testing.TB, m *machine) (lsMachine, bool) {
	t.Helper()
	var ls struct {
		Machines []lsMachine `json:"machines"`
	}
	m.unattended(t, &ls, "ls")
	for _, l := range ls.Machines {
		if l.Name == m.name {
			return l, true
		}
	}
	return lsMachine{}, false
}

// wantInPlace marks m's disk (outside /work and home, which a new machine
// keeps) and returns a check that the machine was changed in place.
func wantInPlace(t testing.TB, m *machine) func(what string) {
	t.Helper()
	mark := fmt.Sprintf("/var/tmp/vmchamp-live-inplace-%d", time.Now().UnixNano())
	m.sh(t, "touch "+mark)
	return func(what string) {
		t.Helper()
		if _, err := m.ssh(t, sshTimeout, "test -e "+mark); err != nil {
			t.Errorf("%s made a new machine: %s is gone", what, mark)
		}
	}
}

// vmMainStory: network internet and the machine's life cycle (start,
// stop, reboots, killed qemu, logs, nested, replace, rm). Without host,
// the guest's part only.
func vmMainStory(t *testing.T, m *machine, deadline time.Time, host bool) {
	// Its slot is free once the story ends, also after a failure.
	defer m.finish(t)
	st := &stepper{t: t, deadline: deadline}
	if host {
		st.step("start-running", func(t *testing.T) {
			before := m.bootID(t)
			out := m.start(t, startTimeout)
			if m.bootID(t) != before {
				t.Errorf("start on a running machine started it again:\n%s", indent(out))
			}
			copyNow(t, m)
		})
		st.step("bridge-hung", func(t *testing.T) { bridgeHung(t, m) })
	}
	st.step("stop-start", func(t *testing.T) {
		// A program that takes the power button for itself, as Plasma does.
		m.sh(t, "sudo systemd-run --unit=e2e-inhibit systemd-inhibit --what=handle-power-key:shutdown --mode=block sleep 600")
		waitUntil(t, 10*time.Second, "the inhibitor", func() (bool, string) {
			out, _ := m.ssh(t, sshTimeout, "systemd-inhibit --list")
			return strings.Contains(out, "handle-power-key"), out
		})
		t0 := time.Now()
		out := m.must(t, cmdTimeout, "stop")
		if d := time.Since(t0); d > 40*time.Second {
			t.Errorf("stop with an inhibitor took %v:\n%s", d, indent(out))
		}
		if st := m.statusJSON(t); st.State != "stopped" {
			t.Errorf("after stop the machine is %q:\n%s", st.State, indent(out))
		}
		if pid := m.pidOf("qemu.pid"); pidAlive(pid) {
			t.Errorf("qemu (%d) still runs after stop", pid)
		}
		m.must(t, cmdTimeout, "ls")
		if l, ok := lsEntry(t, m); !ok || l.State != "stopped" {
			t.Errorf("unattended ls after stop: %+v", l)
		}
		stdioStopped(t, m)
		m.start(t, startTimeout)
		copyNow(t, m)
	})
	st.check("network-internet", func(t *testing.T) { internetChecks(t, m) })
	st.check("dns", func(t *testing.T) { internetDNS(t, m) })
	st.check("root-login", func(t *testing.T) { rootLogin(t, m) })
	st.check("start-command", func(t *testing.T) { startCommand(t, m) })
	st.check("x11-forward", func(t *testing.T) { x11Forward(t, m) })
	if host {
		st.check("port-forward", func(t *testing.T) { portForwards(t, m) })
	}
	st.check("scp-git", func(t *testing.T) { transfers(t, m) })
	st.check("vim-defaults", func(t *testing.T) { checkVim(t, m) })
	st.check("apt-cache", func(t *testing.T) { checkApt(t, m) })
	st.check("share-modes", func(t *testing.T) { shareModes(t, m) })
	st.step("reboot-inside", func(t *testing.T) {
		for i := range cfg.reboots {
			t.Logf("reboot %d of %d", i+1, cfg.reboots)
			rebootInside(t, m, lanCheckKey)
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
	st.step("rm", func(t *testing.T) { rmKeepsWork(t, m) })
}

// rmKeepsWork: rm ends the vm without a shutdown, and what a program just
// wrote into /work through a mapping is there all the same.
func rmKeepsWork(t *testing.T, m *machine) {
	m.sh(t, "nohup /work/probe mmap /work/e2e-mmap 600 > /tmp/mmap.log 2>&1 < /dev/null & for i in $(seq 50); do grep -q written /tmp/mmap.log && exit 0; sleep 0.1; done; cat /tmp/mmap.log; exit 1")
	rmAndCheck(t, m)
	b, err := os.ReadFile(filepath.Join(m.dir, "e2e-mmap"))
	if err != nil || strings.Trim(string(b), "m") != "" || len(b) != 64<<10 {
		t.Errorf("rm lost what was written through mmap: %d bytes, %v", len(b), err)
	}
}

// vmHostSteps: killed qemu, logs and the console log's cap (host side).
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
		waitUntil(t, 30*time.Second, "unattended status to say stopped", func() (bool, string) {
			st, ok := m.state(t)
			return ok && st.State == "stopped", fmt.Sprintf("%+v", st)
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
		if out := m.must(t, cmdTimeout, "logs", "--console", "--previous"); !strings.Contains(out, killConsoleMark) {
			t.Errorf("logs --console --previous lacks the boot before kill-qemu:\n%s", indent(tail(out, 20)))
		}
		out = m.must(t, cmdTimeout, "logs", "--bridge")
		if !strings.Contains(out, "connected to the machine") {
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

// consoleLogin waits for getty's login prompt in logs --console; getty is
// Type=idle, so it may come after the machine says it runs.
func consoleLogin(t *testing.T, m *machine) {
	t.Helper()
	waitUntil(t, 30*time.Second, "login: in logs --console", func() (bool, string) {
		out, _ := m.run(t, cmdTimeout, "logs", "--console")
		return strings.Contains(out, "login:"), tail(out, 20)
	})
}

// consoleMax is the suite's VMCHAMP_CONSOLE_MAX (vmchamp's default 8 MiB).
// Small because a serial port takes ~25 KB/s: a bigger flood can stall the
// guest long enough for ssh's keepalive to give up.
const consoleMax = 128 << 10

// consoleCap: 1.5x the cap written to the serial console (via systemd-run,
// so the slow port can't hold ssh) rotates into console.log.1 at the cap.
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

// internetChecks: network internet reaches the internet but not the host
// (loopback via the alias, or its LAN address).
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

// internetDNS: network internet reaches netd's and internet resolvers
// (UDP and TCP), but not the LAN's.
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

// vmIsolatedStory: a filtered and a closed machine at once: rules, live and
// in-place network switches, killed vsockd, vsock probes, reboots. Without
// host, the guest's part; clock-after-pause also on alma8 (oldest kernel).
func vmIsolatedStory(t *testing.T, d *plan.Distro, deadline time.Time, host bool) {
	f, c := newMachinePair(t, machineOpts{backend: "vm", distro: d, role: "filt", network: "filtered"},
		machineOpts{backend: "vm", distro: d, role: "closed", network: "closed"})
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
	// netd's rules beyond the core: host side.
	st.check("filtered", func(t *testing.T) { filteredChecks(t, f, h, host) })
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
		st.step("kill-netd", func(t *testing.T) { killVMNetd(t, f) })
		st.check("vsockd-cage", func(t *testing.T) { vsockCage(t, c) })
		st.check("netd-cage", func(t *testing.T) { netdCage(t, f.pidOf("netd.pid"), f.runtimeDir()) })
	}
	if cfg.full {
		st.check("vsock-probes", func(t *testing.T) { vsockProbes(t, f, c) })
		st.step("reboot-filtered", func(t *testing.T) {
			for i := range cfg.reboots {
				t.Logf("reboot %d of %d", i+1, cfg.reboots)
				rebootInside(t, f, lanCheckKey)
			}
			if code, out := curl(t, f, "", allowedURL()); !okCode(code) {
				t.Errorf("%s after the reboot: %s", allowedURL(), out)
			}
		})
		st.step("reboot-closed", func(t *testing.T) {
			rebootInside(t, c, isolatedCheckKey)
		})
	}
	st.check("selinux", func(t *testing.T) {
		selinuxCheck(t, f)
		selinuxCheck(t, c)
	})
	if host {
		st.step("network-live", func(t *testing.T) { networkLive(t, f, h) })
		st.step("network-until-stop", func(t *testing.T) { networkUntilStop(t, f, true) })
		st.step("network-in-place", func(t *testing.T) { filteredInPlace(t, f) })
		st.check("forward-closed", func(t *testing.T) { portForwards(t, c) })
	}
	st.step("closed-in-place", func(t *testing.T) { closedInPlace(t, c, h) })
	st.step("rm", func(t *testing.T) {
		rmAndCheck(t, f)
		rmAndCheck(t, c)
	})
}

// closedInPlace: closed -> filtered -> closed in place. A running machine
// cannot switch into or out of closed, so network only saves it until a restart.
func closedInPlace(t *testing.T, m *machine, h *hostListener) {
	saveRules(t, m, []string{allowedRule() + " # the internet URL"})
	for _, n := range []string{"filtered", "closed"} {
		t.Run(n, func(t *testing.T) {
			prev := m.network
			// Saved, not applied: the running machine keeps its mode.
			out := m.must(t, cmdTimeout, "setup", "network="+n)
			if st := m.statusJSON(t); st.Network != prev || st.State != "running" || !strings.Contains(m.settingsText(t), "\nnetwork = \""+n+"\"\n") {
				t.Errorf("network %s on a running %s machine: unattended status %+v, settings:\n%s\nits output:\n%s", n, prev, st, indent(m.settingsText(t)), indent(out))
			}
			if prev == "closed" {
				noNIC(t, m)
			}
			inPlace := wantInPlace(t, m)
			m.must(t, cmdTimeout, "stop")
			m.network = n
			t0 := time.Now()
			out = m.start(t, startTimeout)
			t.Logf("%s → %s: start %v", prev, n, time.Since(t0).Round(100*time.Millisecond))
			inPlace("start after the change to " + n)
			if st := m.statusJSON(t); st.Network != n {
				t.Errorf("start after the change to %s: unattended status says network %q:\n%s", n, st.Network, indent(out))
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

// filteredInPlace: filtered -> all -> internet -> filtered by restarts, in
// place; the rules count again once filtered.
func filteredInPlace(t *testing.T, m *machine) {
	for _, n := range []string{"all", "internet", "filtered"} {
		t.Run(n, func(t *testing.T) {
			inPlace := wantInPlace(t, m)
			m.must(t, cmdTimeout, "stop")
			if n == "filtered" {
				// filteredAny left allow-all rules: reset them while stopped.
				saveRules(t, m, []string{allowedRule() + " # the internet URL"})
			}
			m.setSetting(t, "network", n)
			m.network = n
			out := m.start(t, startTimeout)
			inPlace("start after the change to " + n)
			if st := m.statusJSON(t); st.Network != n {
				t.Errorf("start after the change to %s: unattended status says network %q:\n%s", n, st.Network, indent(out))
			}
			// start's own LAN isolation check ran (its task line).
			if n != "all" && !hasWords(out, "LAN") {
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

// allowedRule lets allowedURL through: HTTPS to its name.
func allowedRule() string { return "allow name/https " + hostOf(allowedURL()) + ":@https" }

// distroGroup is d's mirror group: the family (@debian for debian-sid, @alma for alma10).
func distroGroup(d *plan.Distro) string {
	n, _, _ := strings.Cut(d.Name, "-")
	return "@" + strings.TrimRight(n, "0123456789")
}

// filteredChecks: with no rules nothing gets out. After filter add (applied
// at once) only allowed names get out: other names are NXDOMAIN, other DNS
// servers unreachable, a forged TLS server name or HTTP Host on an allowed
// address is cut, raw addresses, unruled ports and the LAN are refused.
// more adds the host-side rule checks.
func filteredChecks(t *testing.T, m *machine, h *hostListener, more bool) {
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
	for _, l := range lines {
		// A comment goes in --note (a # in the rule is refused).
		rule, note, ok := strings.Cut(l, " # ")
		words := strings.Fields(rule)
		if ok {
			words = append([]string{"--note", note}, words...)
		}
		addRule(t, m, words...)
	}
	// Numbered rules, the note as comment; github.com is a shared host.
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !hasWords(out, allowedRule()) {
		t.Errorf("filter: %v\n%s", err, indent(out))
	}
	fs := m.filterJSON(t)
	if got := fs.ruleTexts(); len(got) != 4 || got[0] != allowedRule() || got[1] != "allow ip/tcp github.com:@ssh" || fs.Rules[0].Num != 1 || fs.Rules[0].Comment != "the internet URL" {
		t.Errorf("unattended filter, the rules: %+v", fs.Rules)
	}
	shared := false
	for _, s := range fs.SharedHosts {
		shared = shared || s.Text == "allow ip/tcp github.com:@ssh"
	}
	if !shared {
		t.Errorf("unattended filter: no shared host of allow ip/tcp github.com:@ssh: %+v", fs.SharedHosts)
	}
	// A new rules file has the distro's group suggested (commented out).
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
	// A package through @distro.
	if out, err := m.ssh(t, 10*time.Minute, pkgInstall("tree")+" 2>&1 && tree --version"); err != nil {
		t.Errorf("install tree: %v\n%s", err, indent(tail(out, 30)))
	}
	// Each refusal is recorded; the bridge log names it once a minute at most.
	var never time.Time
	m.waitEvent(t, never, 45*time.Second, "dns "+denied, func(e blockEvent) bool {
		return e.Kind == "dns" && e.Name == denied && e.Rule == 0
	}, func() { m.ssh(t, sshTimeout, "getent hosts "+denied) })
	m.waitEvent(t, never, 45*time.Second, "TLS server name "+denied, func(e blockEvent) bool {
		return e.Kind == "tcp" && e.Name == denied && e.Carries == "https" && e.Rule == 0
	}, func() { curl(t, m, "--resolve "+denied+":443:"+ip, "https://"+denied+"/") })
	// Forged Host on port 80: refused by Host where a name/http rule holds
	// the address (Debian's @distro), else by address before any byte
	// (NETD-1/2: a name/ rule takes only its own names' addresses).
	m.waitEvent(t, never, 45*time.Second, "HTTP Host "+denied+" or "+ip+":80 by address", func(e blockEvent) bool {
		return e.Kind == "tcp" && (e.Name == denied && e.Carries == "http" || e.Addr == ip && e.Port == 80)
	}, func() { curl(t, m, "-H 'Host: "+denied+"'", "http://"+ip+"/") })
	m.waitEvent(t, never, 45*time.Second, ip+":22 without a rule", func(e blockEvent) bool {
		return e.Kind == "tcp" && e.Addr == ip && e.Port == 22 && e.Rule == 0
	}, func() { probeTCP(t, m, ip+":22") })
	if log := m.bridgeSince(0); strings.Count(log, "deny dns "+denied+":") > 3 {
		t.Errorf("the bridge log names the refused %s more than once a minute:\n%s", denied, indent(tail(log, 30)))
	}
	blockedChecks(t, m, denied)
	if st := m.statusJSON(t); st.Network != "filtered" {
		t.Errorf("unattended status of a filtered machine: network %q", st.Network)
	}
	if in := m.infoJSON(t); in.Network.Mode != "filtered" || !in.Network.Rules || in.Network.Gateway == "" ||
		!strings.HasSuffix(in.Network.HostAlias, ".254") || in.Filter == nil || len(in.Filter.Rules) != 4 {
		t.Errorf("vmchamp-info --json of a filtered machine: %+v", in)
	}
	infoFilterChecks(t, m, denied)
	if !more {
		return
	}
	t.Run("names", func(t *testing.T) { filteredNames(t, m, h, ip) })
	t.Run("lan", func(t *testing.T) { filteredLAN(t, m) })
	t.Run("icmp", func(t *testing.T) { filteredICMP(t, m) })
	t.Run("any", func(t *testing.T) { filteredAny(t, m, h, ip) })
}

// infoFilterChecks: in-guest vmchamp-info filter (show, test, blocked) after
// filteredChecks; rules-file comments never reach the guest.
func infoFilterChecks(t *testing.T, m *machine, denied string) {
	t.Helper()
	out := m.sh(t, "vmchamp-info filter")
	t.Logf("vmchamp-info filter:\n%s", indent(out))
	t.Logf("vmchamp-info filter test %s, blocked:\n%s", denied, indent(m.sh(t, "vmchamp-info filter test "+denied+"; vmchamp-info filter blocked")))
	wantWords(t, "vmchamp-info filter", out, allowedRule(), "allow ip/tcp github.com:@ssh", "@distro")
	var rules []string
	if in := m.infoJSON(t); in.Filter != nil {
		for _, r := range in.Filter.Rules {
			rules = append(rules, fmt.Sprintf("%d %s", r.Num, r.Text))
		}
	}
	if len(rules) != 4 || rules[0] != "1 "+allowedRule() || rules[1] != "2 allow ip/tcp github.com:@ssh" {
		t.Errorf("vmchamp-info --json, the rules: %q", rules)
	}
	// The rules file's comments stay on the host (the test's own note).
	for _, o := range []string{out, m.sh(t, "vmchamp-info"), m.sh(t, "vmchamp-info --json"), m.sh(t, "vmchamp-info filter blocked")} {
		if strings.Contains(o, "the internet URL") || strings.Contains(o, "#") {
			t.Errorf("a comment of the rules file in the machine:\n%s", indent(o))
		}
	}
	if nt, code := m.guestFilterTest(t, allowedURL()); code != 0 || !nt.Allowed || len(nt.Answers) == 0 || nt.Answers[0].Rule == nil ||
		nt.Answers[0].Rule.Num != 1 || nt.Answers[0].Rule.Text != allowedRule() {
		t.Errorf("vmchamp-info filter test %s: exit %d, %+v", allowedURL(), code, nt)
	}
	if nt, code := m.guestFilterTest(t, denied); code != 1 || nt.Allowed || len(nt.Answers) == 0 || nt.Answers[0].Rule != nil ||
		nt.Answers[0].Ask != "allow name/https "+denied+":@https" {
		t.Errorf("vmchamp-info filter test %s: exit %d, %+v", denied, code, nt)
	}
	if got, err := m.ssh(t, sshTimeout, "vmchamp-info filter test 'not a target'"); exitCode(err) != 2 {
		t.Errorf("vmchamp-info filter test of a wrong target: %v\n%s", err, indent(got))
	}
	var bl struct {
		Live    bool `json:"live"`
		Targets []struct {
			Target string `json:"target"`
		} `json:"targets"`
	}
	got := m.sh(t, "vmchamp-info filter blocked --json")
	err := json.Unmarshal([]byte(got), &bl)
	listed := false
	for _, x := range bl.Targets {
		listed = listed || x.Target == denied
	}
	if err != nil || !bl.Live || !listed {
		t.Errorf("vmchamp-info filter blocked --json, no %s live: %v\n%s", denied, err, indent(got))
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

// saveRules replaces m's rules file as the filter view does (atomic rename)
// and returns vmchamp filter's output.
func saveRules(t *testing.T, m *machine, lines []string) string {
	t.Helper()
	writeAtomic(t, m.rulesFile(), strings.Join(lines, "\n")+"\n")
	out, err := m.run(t, cmdTimeout, "filter")
	if err != nil {
		t.Fatalf("filter after the rules changed: %v\n%s", err, indent(out))
	}
	return out
}

// writeAtomic writes path as vmchamp does: a new file renamed over it.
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

// filteredNames: live name rules. A deny above name/https * still lets the
// name resolve (DNS goes by allow rules) but cuts its HTTPS, also as TLS
// server name on an allowed address; a raw address stays shut under *;
// the name is checked on non-443 ports too. filter warns of a never-matching
// rule and an outside resolver.
func filteredNames(t *testing.T, m *machine, h *hostListener, ip string) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	gw, alias := netdNet(t, m)
	since := time.Now()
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
	fs := m.filterJSON(t)
	if got := fs.ruleTexts(); len(got) != 7 || got[6] != "deny ip/tcp github.com:@ssh" ||
		!fs.warned("deny ip/tcp github.com:@ssh") || !fs.warned("allow ip/udp 8.8.8.8/32:@dns") {
		t.Errorf("unattended filter: rules %q, warnings %q\nfilter:\n%s", got, fs.Warnings, indent(out))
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
	m.waitEvent(t, since, 45*time.Second, "the rule that denied "+denied, func(e blockEvent) bool {
		return e.Kind == "tcp" && e.Name == denied && e.Carries == "https" && e.Rule == 1 && e.RuleText == "deny name/https "+denied+":@https"
	}, func() { curl(t, m, "", cfg.denied) })
	nameOnPort8443(t, m, ip)
}

// nameOnPort8443: netd checks the TLS server name on port 8443 too. No server
// answers there, so the bridge log (not curl) tells refused from passed.
func nameOnPort8443(t *testing.T, m *machine, ip string) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	try := func(name string) {
		curl(t, m, "--connect-timeout 5 --max-time 8 --resolve "+name+":8443:"+ip, "https://"+name+":8443/")
	}
	since := time.Now()
	try(denied)
	m.waitEvent(t, since, 45*time.Second, "TLS server name "+denied+" on :8443", func(e blockEvent) bool {
		return e.Kind == "tcp" && e.Addr == ip && e.Port == 8443 && e.Name == denied && e.Carries == "https" && e.Rule == 0
	}, func() { try(denied) })
	mark := m.bridgeMark()
	try(allowed)
	time.Sleep(2 * time.Second)
	if log := m.bridgeSince(mark); strings.Contains(log, "deny tcp "+ip+":8443") {
		t.Errorf("netd refused TLS server name %s on :8443 (allow name/https %s:8443):\n%s", allowed, allowed, indent(tail(log, 20)))
	}
	if out, err := filterTestRun(t, m, "https://"+allowed+":8443/", true); err != nil || !hasWords(out, "rule 3") {
		t.Errorf("filter test https://%s:8443/: %v\n%s", allowed, err, indent(out))
	}
}

// filteredAny: a deny above allow ip/tcp @internet:@allports cuts that
// name's HTTPS; raw addresses pass; LAN and host stay out (@internet has
// neither); filter rm of the deny applies at once.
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
		// Only the log says why (the record has no reason).
		deniedLogged(t, m, mark, "netd refusing the host's gateway "+gw, func(log string) bool {
			return logDenies(log, "deny tcp "+gw+":80", "private")
		}, try)
	}
	// filter rm by text: the deny goes, at once.
	if out, err := m.run(t, cmdTimeout, append([]string{"filter", "rm"}, strings.Fields(deny)...)...); err != nil || slices.Contains(m.filterJSON(t).ruleTexts(), deny) {
		t.Fatalf("filter rm %s: %v\n%s", deny, err, indent(out))
	}
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s right after filter rm of its deny (ip/tcp @internet): %s", cfg.denied, out)
	}
}

// filterTestChecks: filter test names the deciding rule (and group entry)
// of allowed targets, and the rule to ask for of denied ones.
func filterTestChecks(t *testing.T, m *machine) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	mirror := m.distro.RepoHostsFor(runtime.GOARCH)[0]
	for _, c := range []struct {
		arg     string
		allowed bool
		want    []string
	}{
		{allowedURL(), true, []string{"rule 1", allowedRule()}},
		{"github.com:22", true, []string{"rule 2", "allow ip/tcp github.com:@ssh"}},
		{"http://" + mirror + "/", true, []string{"rule 3", "allow name/http @distro:@http", mirror}},
		{cfg.denied, false, []string{"allow name/https " + denied + ":@https"}},
		{allowed + ":22", false, []string{"allow ip/tcp " + allowed + ":@ssh"}},
	} {
		out, err := filterTestRun(t, m, c.arg, c.allowed)
		if err != nil || !hasWords(out, c.want...) {
			t.Errorf("filter test %s: %v, want %q:\n%s", c.arg, err, c.want, indent(out))
		}
	}
}

// filterTestRun runs filter test arg; err nil if it exits 0 (allowed) or 1 (denied) as wanted.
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

// filteredGroups: global groups (m's own config): include/exclude honoured
// and named by filter test; a ports group changed while running applies
// at once in the same netd.
func filteredGroups(t *testing.T, m *machine) {
	if m.config == live.config {
		t.Fatalf("%s: the global groups need a config of the machine's own", m.name)
	}
	_, alias := netdNet(t, m)
	a, b := listenOn(t, "127.0.0.1"), listenOn(t, "127.0.0.1")
	g, ng := "@e2e-ports", "@e2e-net"
	groups := map[string][]string{}
	// setGlobal sets group name to lines; no lines removes it.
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
	if out, err := m.run(t, cmdTimeout, "filter", "groups", "show", g); err != nil || !hasWords(out, g) {
		t.Errorf("filter groups show %s: %v\n%s", g, err, indent(out))
	}
	if gs := m.groupsJSON(t, g); len(gs) != 1 || gs[0].Kind != "ports" || gs[0].Source != "global" || !slices.Equal(gs[0].Include, []string{a.port()}) {
		t.Errorf("unattended groups %s: %+v", g, gs)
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
		in: {"rule 1", ng, "1.0.0.0/15"},
		ex: {"rule 1", ng, "1.0.0.0/15", "exclude 1.1.1.1/32"},
	} {
		out, err := filterTestRun(t, m, arg, arg == in)
		if err != nil || !hasWords(out, want...) {
			t.Errorf("filter test %s: %v, want %q:\n%s", arg, err, want, indent(out))
		}
	}

	// Rules without them, then the global groups go.
	saveRules(t, m, []string{allowedRule()})
	setGlobal(g)
	setGlobal(ng)
}

// logDenies: a bridge log line has refusal key ("deny tcp 10.0.0.1:80") with reason why.
func logDenies(log, key, why string) bool {
	for l := range strings.SplitSeq(log, "\n") {
		if i := strings.Index(l, key+": "); i >= 0 && hasWords(l[i+len(key):], why) {
			return true
		}
	}
	return false
}

// statusLine is the status line whose first word is key, "" if none.
func statusLine(out, key string) string {
	for l := range strings.SplitSeq(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == key {
			return l
		}
	}
	return ""
}

// deniedLogged waits 45s for a refusal logged after mark. netd rate-limits
// ("N more denied"), so the line may be only counted: then again() retries
// in the next window.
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

// lanTarget is the host's private default gateway and a TCP port it
// answers on; "" if none.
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

// filteredLAN: @lan, a LAN port or address opens the LAN gateway, a deny
// above shuts it (first match wins). None opens the host: its LAN address
// stays refused even with an address rule; its 127.0.0.1 needs @host.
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
	// h (if set) must see a connection exactly when want.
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
	// The alias is the host's 127.0.0.1: the LAN-only listener is not there.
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
		return logDenies(log, "deny tcp "+lanAt, "host")
	}, func() { reach(r, lanAt, false, onLAN) })

	// An address rule for the host's own LAN address opens nothing.
	r = set("allow ip/tcp "+lan+"/32:@allports", "allow ip/tcp @lan:@allports")
	reach(r, lanAt, false, onLAN)
	reach(r, loAt, false, onLo)
	if port == "" {
		return
	}
	r = set("deny ip/tcp "+gw+"/32:@allports # above @lan: holds", "allow ip/tcp @lan:@allports")
	since := time.Now()
	reach(r, gw+":"+port, false, nil)
	m.waitEvent(t, since, 45*time.Second, "the deny of "+gw, func(e blockEvent) bool {
		return e.Kind == "tcp" && e.Addr == gw && strconv.Itoa(e.Port) == port && e.Rule == 1 && e.RuleText == "deny ip/tcp "+gw+"/32:@allports"
	}, func() { reach(r, gw+":"+port, false, nil) })

	// Another port is netd's refusal (the log tells it from a closed port).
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
			return logDenies(log, "deny tcp "+gw+":"+other, "private")
		}, func() { reach(r, gw+":"+other, false, nil) })
	}
}

// filteredICMP: ping needs an ip/icmp rule (not tcp); @internet excludes
// LAN and host; 0.0.0.0/0 includes the LAN, not the host. Refused pings
// get an immediate admin-prohibited reply.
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
	// netd answers admin-prohibited itself (iputils: "Packet filtered").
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
	if in := m.infoJSON(t); in.Network.Mode != "closed" || in.Network.Internet || in.Network.LAN || in.Network.Host {
		t.Errorf("vmchamp-info --json in closed: %+v", in.Network)
	}
	if code, out := curl(t, m, "", cfg.internet); okCode(code) {
		t.Errorf("%s from network closed: %s", cfg.internet, out)
	}
	openNow(t, m, "/work")
	// Only text status has the isolation line (direct egress probe).
	if out, _ := m.run(t, cmdTimeout, "status"); !hasWords(statusLine(out, "isolation"), "blocked") {
		t.Errorf("status of a closed machine, its isolation:\n%s", indent(out))
	}
}

// vsockProbes: guest AF_VSOCK reaches neither the host (CID 2), other CIDs,
// nor the other machine with the same CID 3. CID 1 is skipped (loopback =
// the guest itself); VMADDR_CID_ANY must be refused or hit the guest's own
// listener (new kernels loop it back).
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
	// Same CID 3 on both: filtered must not land on closed's listener.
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
	m.start(t, startTimeout)
	if _, err := m.ssh(t, sshTimeout, "test -e /etc/vmchamp-live-kept"); err != nil {
		t.Errorf("the machine's files are gone after nested=true")
	}
	if out := m.sh(t, "id -nG"); !slices.Contains(strings.Fields(out), "kvm") {
		t.Errorf("the user is not in group kvm: %s", out)
	}
	if out, ok := probe(t, m, "kvm"); !ok {
		t.Errorf("KVM_CREATE_VM as the user: %s (%s)", out, m.sh(t, "ls -l /dev/kvm 2>&1"))
	}
	if in := m.infoJSON(t); !in.Nested || in.KVM != "usable" {
		t.Errorf("vmchamp-info --json with nested: nested %t, kvm %q", in.Nested, in.KVM)
	}
	// Off again, still without a new machine: the user leaves kvm.
	m.must(t, cmdTimeout, "stop")
	m.setSetting(t, "nested", "false")
	m.start(t, startTimeout)
	if out := m.sh(t, "id -nG"); slices.Contains(strings.Fields(out), "kvm") {
		t.Errorf("without nested the user is in group kvm: %s", out)
	}
}

// outdatedReplace: sudo=false makes the machine outdated; start without a
// terminal refuses naming --yes, in a terminal it asks and replaces.
func outdatedReplace(t *testing.T, m *machine) {
	m.sh(t, "sudo touch /etc/vmchamp-live-old")
	m.setSetting(t, "sudo", "false")
	out := m.start(t, startTimeout)
	if st := m.statusJSON(t); len(st.Outdated) == 0 {
		t.Errorf("unattended status after start on the running machine: not outdated:\n%s", indent(out))
	}
	m.must(t, cmdTimeout, "stop")
	out, err := m.run(t, startTimeout, "start", "--detach")
	wantRefused(t, "start without a terminal on the outdated machine", out, err, "--yes")
	if st := m.statusJSON(t); st.State != "stopped" || len(st.Outdated) == 0 {
		t.Errorf("unattended status after start without a terminal: %s, outdated %q", st.State, st.Outdated)
	}
	tm := m.startTerm(t, startTimeout, "start")
	tm.expect(t, startTimeout, `\[y/N\]`)
	tm.send("y\r")
	// The ssh session start ends in.
	tm.expect(t, startTimeout, `[$#] *$|\$ `)
	tm.send("sudo -n true 2>/dev/null || echo NO-SUDO; test -e /etc/vmchamp-live-old || echo OLD-GONE; exit\r")
	tm.expect(t, time.Minute, `NO-SUDO`)
	tm.expect(t, time.Minute, `OLD-GONE`)
	if err := tm.wait(time.Minute); err != nil {
		t.Errorf("start in a terminal: %v\n%s", err, indent(tail(tm.text(), 20)))
	}
	if st := m.statusJSON(t); len(st.Outdated) != 0 {
		t.Errorf("unattended status after the replace: still outdated %q", st.Outdated)
	}
}

// pruneBuilder frees the builder's data disk (~5 GiB a distro; disk space is
// the limit) once a base is made. Only in the run's own cache and while no
// build holds the builder's lock.
func pruneBuilder(t *testing.T) {
	if !cfg.prune || cfg.cache != "" {
		return
	}
	if !pruneBuilderData(live.cache) {
		t.Logf("the builder is in use: its data disk stays")
	}
}

// baseOf is the base disk m was made of, from machine.json; "" if unreadable.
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

// late says why steps are skipped once the distro's deadline passed.
func (s *stepper) late() string {
	if !s.deadline.IsZero() && time.Now().After(s.deadline) {
		return fmt.Sprintf("the distro's %v (%s) are up", cfg.distroTO, envMaxDistro)
	}
	return ""
}

// bridgeHung: start does not wait on a hung bridge (SIGSTOP, lock still says
// ready): it stops it within seconds (SIGTERM, SIGCONT) and starts a new one.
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
	// A new bridge, ready: its lock file names it.
	waitUntil(t, 10*time.Second, "a new bridge, ready", func() (bool, string) {
		b, _ := os.ReadFile(m.cacheFile(".bridge.lock"))
		first, _, _ := strings.Cut(string(b), "\n")
		p, err := strconv.Atoi(strings.TrimSuffix(first, " ready"))
		return err == nil && strings.HasSuffix(first, " ready") && p != pid && pidAlive(p), fmt.Sprintf("lock file %q; start said:\n%s", b, indent(out))
	})
	// The takeover (4 s) and a new bridge's ssh, not bridgeReady (20 s).
	if took > 15*time.Second {
		t.Errorf("start with a hung bridge took %s:\n%s", took, indent(out))
	}
	m.waitBridge(t, mark, 30*time.Second, fmt.Sprintf(`stopped the bridge \(pid %d\b`, pid), `serving `+m.name, `connected to the machine`)
	waitUntil(t, 10*time.Second, "the hung bridge to end", func() (bool, string) {
		return !pidAlive(pid), fmt.Sprintf("pid %d", pid)
	})
	copyNow(t, m)
	t.Logf("start with a hung bridge took %s", took.Round(100*time.Millisecond))
}
