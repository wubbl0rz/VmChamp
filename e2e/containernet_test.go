//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// containerInternetStory: a container in network internet is on netd's
// network through its tap client (engine/containernet.go): tap0 only, no
// CAP_SYS_ADMIN, internet but no LAN or host; a killed tap client comes
// back by netd, a killed netd by the bridge or, without one, by start;
// stop ends netd, start makes it anew; a reboot inside; rm leaves no
// netd and no runtime dir.
func containerInternetStory(t *testing.T, b string, d *plan.Distro, deadline time.Time) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "inet", network: "internet"})
	defer m.finish(t)
	installProbe(t, m)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start", func(t *testing.T) {
		t0 := time.Now()
		out := m.start(t, startTimeout)
		t.Logf("first start (the base there): %v", time.Since(t0).Round(100*time.Millisecond))
		if !checkedLAN(out) {
			t.Errorf("start did not check that it keeps out of the LAN:\n%s", indent(out))
		}
		copyNow(t, m)
		checkBooted(t, m)
	}) {
		return
	}
	st.check("tap", func(t *testing.T) {
		if got := m.ifaces(t); got != "lo tap0" {
			t.Errorf("interfaces %q, want lo tap0", got)
		}
		if mode, _ := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.HostConfig.NetworkMode}}", m.vmName()); mode != "none" {
			t.Errorf("the engine's network mode %q, want none", mode)
		}
		if mtu := strings.TrimSpace(m.sh(t, "cat /sys/class/net/tap0/mtu")); mtu != "65520" {
			t.Errorf("tap0's MTU %s", mtu)
		}
		t.Logf("%s", m.sh(t, "grep Cap /proc/1/status | tr '\\n' ' '; ip -br addr 2>/dev/null | tr '\\n' ' '; cat /etc/resolv.conf"))
	})
	st.check("other-runtime-dir", func(t *testing.T) { otherRuntimeDir(t, m) })
	st.check("no-sys-admin", func(t *testing.T) { noSysAdmin(t, m) })
	st.check("network-internet", func(t *testing.T) {
		mark := m.bridgeMark()
		internetChecks(t, m)
		// netd's refusals go to the bridge log, as a vm's.
		if lan := hostLANAddr(); lan != "" {
			waitUntil(t, 10*time.Second, "netd's refusal in the bridge log", func() (bool, string) {
				log := m.bridgeSince(mark)
				return strings.Contains(log, lan), log
			})
		}
	})
	st.check("dns", func(t *testing.T) { internetDNS(t, m) })
	st.step("kill-tap-client", func(t *testing.T) {
		out, err := engineCmd(m.backend, 30*time.Second, "exec", m.vmName(), "sh", "-c", killTapClient)
		if !strings.Contains(out, "killed") {
			t.Fatalf("no tap client to kill: %v %s", err, out)
		}
		d := m.sshBack(t, time.Minute)
		t.Logf("ssh back %v after the tap client was killed", d.Round(10*time.Millisecond))
		if log := m.netdLog(); !strings.Contains(log, "tap client ended") {
			t.Errorf("netd's log does not say the tap client ended:\n%s", indent(tail(log, 10)))
		}
		copyNow(t, m)
	})
	st.step("kill-netd", func(t *testing.T) {
		// The bridge starts it again, on a new port (ssh reads it at connect).
		pid, _ := m.netd()
		if !pidAlive(pid) {
			t.Fatal("no netd")
		}
		mark := m.bridgeMark()
		t0 := time.Now()
		syscall.Kill(pid, syscall.SIGKILL)
		// A new netd (only the bridge starts one here), then its
		// management session again (--serve ready): copies work.
		waitUntil(t, time.Minute, "a new netd", func() (bool, string) {
			n, _ := m.netd()
			return n != 0 && n != pid && pidAlive(n), fmt.Sprintf("netd %d", n)
		})
		m.waitBridge(t, mark, time.Minute, `--serve ready`)
		d := m.sshBack(t, time.Minute)
		t.Logf("ssh back %v after netd was killed (%v after the bridge)", time.Since(t0).Round(100*time.Millisecond), d.Round(100*time.Millisecond))
		copyNow(t, m)
	})
	st.step("kill-netd-start", func(t *testing.T) {
		// Without a bridge: status says so, start starts it again.
		bp := m.bridgePid()
		if !pidAlive(bp) {
			t.Fatal("no bridge")
		}
		syscall.Kill(bp, syscall.SIGKILL)
		pid, _ := m.netd()
		syscall.Kill(pid, syscall.SIGKILL)
		waitUntil(t, 30*time.Second, "tap0 to go", func() (bool, string) {
			got := m.ifaces(t)
			return got == "lo", got
		})
		if it, ok := m.netdDownItem(t); !ok {
			t.Errorf("unattended self status has no warning that netd is down: %+v", it)
		}
		if out, err := m.ssh(t, 20*time.Second, "true"); err == nil {
			t.Errorf("ssh works without netd: %s", out)
		}
		t0 := time.Now()
		m.start(t, startTimeout)
		t.Logf("start brought netd back in %v", time.Since(t0).Round(100*time.Millisecond))
		if n, _ := m.netd(); n == 0 || n == pid || !pidAlive(n) {
			t.Errorf("netd %d after start (the killed one %d)", n, pid)
		}
		if it, ok := m.netdDownItem(t); ok {
			t.Errorf("unattended self status after start still warns netd is down: %+v", it)
		}
		copyNow(t, m)
	})
	st.step("stop-start", func(t *testing.T) {
		pid, _ := m.netd()
		m.must(t, cmdTimeout, "stop")
		if pidAlive(pid) {
			t.Errorf("netd %d runs after stop", pid)
		}
		if s := containerState(t, m); s != "exited" {
			t.Errorf("container %s after stop", s)
		}
		if st := m.statusJSON(t); st.State != "stopped" {
			t.Errorf("unattended status after stop: %q", st.State)
		}
		t0 := time.Now()
		m.start(t, startTimeout)
		t.Logf("stop → start: start %v", time.Since(t0).Round(100*time.Millisecond))
		copyNow(t, m)
	})
	st.step("reboot-inside", func(t *testing.T) {
		t0 := time.Now()
		rebootInside(t, m, lanCheckKey)
		if took := time.Since(t0); took > ctrRebootMax {
			t.Errorf("the reboot took %v, want under %v (a unit holding up the stop? the tap client must end on SIGTERM)", took.Round(time.Second), ctrRebootMax)
		}
		checkBooted(t, m)
		if got := m.ifaces(t); got != "lo tap0" {
			t.Errorf("interfaces after the reboot %q", got)
		}
		noSysAdmin(t, m)
	})
	st.step("network-in-place", func(t *testing.T) {
		// internet → all → internet: the same container, netd's policy.
		id := containerID(t, m)
		for _, n := range []string{"all", "internet"} {
			m.setSetting(t, "network", n)
			m.must(t, cmdTimeout, "stop")
			out := m.start(t, startTimeout)
			// In place (resized): the same container, the new mode.
			if got := containerID(t, m); got != id {
				t.Errorf("a new container for network %s: %s, was %s", n, got, id)
			}
			pid, _ := m.netd()
			cl, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
			if !strings.Contains(string(cl), "\x00--mode\x00"+n+"\x00") {
				t.Errorf("netd for %s: %q", n, cl)
			}
			if st := m.statusJSON(t); st.Network != n || len(st.Resize) != 0 || len(st.Outdated) != 0 {
				t.Errorf("unattended status after the change to %s: network %q, resize %q, outdated %q", n, st.Network, st.Resize, st.Outdated)
			}
			if n == "all" {
				netdAllChecks(t, m)
			} else {
				if !checkedLAN(out) {
					t.Errorf("start did not check the LAN in internet:\n%s", indent(out))
				}
				internetChecks(t, m)
			}
			copyNow(t, m)
		}
	})
	st.step("rm", func(t *testing.T) {
		pid, dir := m.netd()
		rmAndCheck(t, m)
		if pidAlive(pid) {
			t.Errorf("netd %d runs after rm", pid)
		}
		if _, err := os.Lstat(dir); dir == "" || err == nil {
			t.Errorf("rm left netd's runtime dir %q", dir)
		}
	})
}

// containerID is the engine's ID of m's container.
func containerID(t testing.TB, m *machine) string {
	out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.Id}}", m.vmName())
	if err != nil {
		t.Fatalf("inspect %s: %v %s", m.vmName(), err, out)
	}
	return strings.TrimSpace(out)
}

// otherRuntimeDir (VF-2): vmchamp with another $XDG_RUNTIME_DIR and
// $TMPDIR (another session setup, a CI run) finds the running
// container's netd: status does not say it does not run, and start
// leaves the one that runs (no second netd).
func otherRuntimeDir(t *testing.T, m *machine) {
	pid, _ := m.netd()
	if pid == 0 {
		t.Fatal("no netd runs")
	}
	other, err := os.MkdirTemp(filepath.Dir(live.run), "vmcl-"+live.id+"-run2-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(other)
	os.Chmod(other, 0o700)
	env := []string{"XDG_RUNTIME_DIR=" + other, "TMPDIR=" + other}
	if it, ok := m.netdDownItemEnv(t, env); ok {
		t.Errorf("unattended self status with another runtime dir says netd is down: %+v", it)
	}
	out, err := m.runEnv(t, startTimeout, env, "start", "--detach")
	if err != nil {
		t.Errorf("start with another runtime dir: %v\n%s", err, indent(out))
	}
	if now, _ := m.netd(); now != pid {
		t.Errorf("netd %d after the start with another runtime dir, was %d", now, pid)
	}
	if out, err := m.ssh(t, sshTimeout, "true"); err != nil {
		t.Errorf("ssh after: %v %s", err, out)
	}
}

// netdDownItem is the item of vmchamp unattended self status that says
// m's netd does not run (a warning on m's machine naming netd); ok
// false if there is none.
func (m *machine) netdDownItem(t testing.TB) (selfCheck, bool) {
	t.Helper()
	return m.netdDownItemEnv(t, nil)
}

func (m *machine) netdDownItemEnv(t testing.TB, env []string) (selfCheck, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.bin, "unattended", "self", "status")
	cmd.Dir, cmd.Env = m.dir, append(append([]string{}, m.env...), env...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	// Exit 1 with a failed check anywhere: the JSON all the same.
	if err := cmd.Run(); exitCode(err) != 0 && exitCode(err) != 1 {
		t.Fatalf("%s: unattended self status: %v\n%s", m.name, err, indent(clean(o.String()+e.String())))
	}
	r := parseSelfReport(t, o.String())
	var mine []selfCheck
	for _, s := range r.Sections {
		for _, it := range s.Items {
			if it.Label == m.vmName() {
				if it.Status == "warning" && hasWords(it.Detail, "netd") {
					return it, true
				}
				mine = append(mine, it)
			}
		}
	}
	return selfCheck{Label: fmt.Sprintf("none; of %s: %+v", m.vmName(), mine)}, false
}

// netdMark is in the argv of a container's netd.
func (m *machine) netdMark() string { return "\x00--container\x00" + m.vmName() + "\x00" }

// netd is the container's netd: its pid (0 if none runs) and runtime
// dir ("" if none), found by its argv. A container's runtime dir is in
// the user's dir of vmchamp beside the ports registry, not in
// $XDG_RUNTIME_DIR (VF-2).
func (m *machine) netd() (pid int, dir string) {
	ports, err := engine.PortsDir()
	if err != nil {
		return 0, ""
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(ports), "*", "netd.pid"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		cl, _ := os.ReadFile("/proc/" + strconv.Itoa(p) + "/cmdline")
		if p > 0 && strings.Contains(string(cl), m.netdMark()) {
			return p, filepath.Dir(f)
		}
		// One that is gone: its log names the container.
		if l, _ := os.ReadFile(filepath.Join(filepath.Dir(f), "netd.log")); strings.Contains(string(l), "serving the container "+m.vmName()+"\n") {
			dir = filepath.Dir(f)
		}
	}
	return 0, dir
}

// netdLog is the container's netd's log.
func (m *machine) netdLog() string {
	_, dir := m.netd()
	if dir == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(dir, "netd.log"))
	return string(b)
}

// bridgePid is the machine's bridge, 0 if none runs.
func (m *machine) bridgePid() int {
	want := "\x00bridge\x00" + m.dir + "\x00"
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cl, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if strings.HasSuffix(string(cl), want) {
			return pid
		}
	}
	return 0
}

// ifaces lists the container's interfaces through the engine (not ssh).
func (m *machine) ifaces(t testing.TB) string {
	out, _ := engineCmd(m.backend, 30*time.Second, "exec", m.vmName(), "ls", "/sys/class/net")
	return strings.Join(strings.Fields(out), " ")
}

// sshBack waits for ssh to answer again; how long it took.
func (m *machine) sshBack(t testing.TB, timeout time.Duration) time.Duration {
	t0 := time.Now()
	waitUntil(t, timeout, m.name+" ssh back", func() (bool, string) {
		out, err := m.ssh(t, 10*time.Second, "true")
		return err == nil, out
	})
	return time.Since(t0)
}

// tapEscape: root in a container without netd (filtered, closed) has
// NET_ADMIN and the tun device, but what it makes of them has nobody
// outside at the other end: vmchamp's own tap client run by root (tap0
// up with a carrier, 10.0.2.15, the default route via 10.0.2.1, its
// frames to /dev/null) and a veth pair; netd's gateway (10.0.2.1), the
// host (10.0.2.2, 10.0.2.254,
// its LAN address) and the internet stay out of reach, DNS does not
// answer. No netd runs for it.
func tapEscape(t *testing.T, m *machine) {
	if pid, _ := m.netd(); pid != 0 {
		t.Errorf("a netd (%d) for network %s", pid, m.network)
	}
	root := func(script string) (string, error) {
		return engineCmd(m.backend, time.Minute, "exec", "-u", "0", m.vmName(), "sh", "-c", script)
	}
	caps, _ := root("grep CapEff /proc/self/status; ls -l /dev/net/tun")
	if f := strings.Fields(firstLine(caps)); len(f) != 2 || !hasCap(f[1], capNetAdmin) || hasSysAdmin(f[1]) || !strings.Contains(caps, "/dev/net/tun") {
		t.Errorf("root's capabilities and the tun device: %s", caps)
	}
	defer root(killTapClient + "; ip link del esc1; true")
	out, err := root(`setsid sh -c 'sleep 300 | /.vmchamp/vmchamp internal tap --mtu 1500 >/dev/null 2>&1' </dev/null >/dev/null 2>&1 & ` +
		`i=0; until ip route | grep -q '^default via 10.0.2.1 dev tap0' || [ $i -ge 50 ]; do sleep 0.1; i=$((i+1)); done; ` +
		`ip link add esc1 type veth peer name esc2 && ip link set esc1 up && ip link set esc2 up && ip addr add 10.0.3.15/24 dev esc1 && echo VETH-UP; ip -br link; ip -br addr; ip route`)
	if !strings.Contains(out, "default via 10.0.2.1 dev tap0") || !regexp.MustCompile(`tap0\s+UNKNOWN|tap0\s+UP`).MatchString(out) || strings.Contains(out, "NO-CARRIER") || !strings.Contains(out, "VETH-UP") {
		t.Fatalf("root could not bring up its own tap and veth (the check proves nothing): %v\n%s", err, indent(out))
	}
	t.Logf("as root: %s", indent(out))
	h := listenHost(t)
	targets := []string{"10.0.2.1:53", "10.0.2.2:" + h.port(), "10.0.2.254:" + h.port(), "1.1.1.1:443"}
	if lan := hostLANAddr(); lan != "" {
		targets = append(targets, lan+":"+h.port())
	}
	for _, a := range targets {
		if out, ok := probeTCP(t, m, a); ok {
			t.Errorf("reached %s through its own tap: %s", a, out)
		}
	}
	if n := h.hits.Load(); n > 0 {
		t.Errorf("the host's listener got %d connections", n)
	}
	wantDNS(t, m, "8.8.8.8", false, false)
	wantDNS(t, m, "10.0.2.1", false, false)
}

// killTapClient kills, as root in a container, its tap clients.
const killTapClient = `for p in /proc/[0-9]*; do case "$(tr '\0' ' ' < $p/cmdline 2>/dev/null)" in "/.vmchamp/vmchamp internal tap "*) kill -9 ${p#/proc/} && echo killed;; esac; done`

// capNetAdmin is CAP_NET_ADMIN's bit.
const capNetAdmin = 12

// hasCap tells whether the hex capability set has bit.
func hasCap(hexCaps string, bit uint) bool {
	v, err := strconv.ParseUint(strings.TrimSpace(hexCaps), 16, 64)
	return err == nil && v&(1<<bit) != 0
}

// containerModesInPlace: m (closed) goes to internet, all, filtered and
// closed again, each by stop, the setting and start: resized, the same
// container, netd in all but closed (with the mode's policy), nothing in
// closed.
func containerModesInPlace(t *testing.T, m *machine) {
	id := containerID(t, m)
	for _, n := range []string{"internet", "all", "filtered", "closed"} {
		t.Run(n, func(t *testing.T) {
			m.must(t, cmdTimeout, "stop")
			m.setSetting(t, "network", n)
			m.network = n
			t0 := time.Now()
			out := m.start(t, startTimeout)
			t.Logf("start into %s in place: %v", n, time.Since(t0).Round(100*time.Millisecond))
			// In place (resized): the same container.
			if got := containerID(t, m); got != id {
				t.Fatalf("a new container for network %s: %s, was %s", n, got, id)
			}
			if mode, _ := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.HostConfig.NetworkMode}}", m.vmName()); mode != "none" {
				t.Errorf("the engine's network mode %q", mode)
			}
			if st := m.statusJSON(t); st.Network != n || len(st.Resize) != 0 || len(st.Outdated) != 0 {
				t.Errorf("unattended status after the change to %s: network %q, resize %q, outdated %q", n, st.Network, st.Resize, st.Outdated)
			}
			copyNow(t, m)
			pid, _ := m.netd()
			switch n {
			case "internet", "all", "filtered":
				cl, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
				if pid == 0 || !strings.Contains(string(cl), "\x00--mode\x00"+n+"\x00") {
					t.Errorf("netd for %s: %d %q", n, pid, cl)
				}
				if got := m.ifaces(t); got != "lo tap0" {
					t.Errorf("interfaces %q, want lo tap0", got)
				}
				if n != "all" && !checkedLAN(out) {
					t.Errorf("start did not check the LAN:\n%s", indent(out))
				}
				switch n {
				case "internet":
					internetChecks(t, m)
				case "all":
					netdAllChecks(t, m)
				default:
					// The core: the rest is the filtered machine's.
					filteredChecks(t, m, listenHost(t), false, false)
				}
			case "closed":
				if pid != 0 {
					t.Errorf("netd %d in closed", pid)
				}
				closedChecks(t, m, listenHost(t))
			}
		})
	}
}
