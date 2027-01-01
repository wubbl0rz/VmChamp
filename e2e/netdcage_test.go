//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// With netdCageEnv (a dir of the test's) set, this test binary runs
// netdCageProbe; netdCageSockEnv are the unix sockets it tries.
const (
	netdCageEnv     = "VMCHAMP_E2E_NETD_CAGE"
	netdCageSockEnv = "VMCHAMP_E2E_NETD_CAGE_SOCKETS"
)

// netdCageProbe tries, from inside the confinement of netd's caged half,
// what a guest that took it over would. It prints one line per try.
func netdCageProbe(dir string) int {
	bare := func(err error) error {
		for u := errors.Unwrap(err); u != nil; u = errors.Unwrap(err) {
			err = u
		}
		return err
	}
	if err := engine.NoExec(); err != nil {
		fmt.Println(err)
		return 3
	}
	home, _ := os.UserHomeDir()
	_, err := os.ReadDir(filepath.Join(home, ".ssh"))
	fmt.Printf("list ~/.ssh: %v\n", bare(err))
	_, err = os.ReadFile(filepath.Join(dir, "key"))
	fmt.Printf("read a key: %v\n", bare(err))
	f, err := os.OpenFile(filepath.Join(dir, "new"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err == nil {
		f.Close()
	}
	fmt.Printf("write: %v\n", bare(err))
	fmt.Printf("exec: %v\n", bare(exec.Command("/bin/true").Run()))
	for _, s := range strings.Split(os.Getenv(netdCageSockEnv), ":") {
		c, err := net.Dial("unix", s)
		if err == nil {
			c.Close()
		}
		fmt.Printf("connect %s: %v\n", s, bare(err))
	}
	return 0
}

// netdCage (B1, B2): the netd of m, whose keeper is pid with its files in
// run, handles the guest's traffic in a confined child without the user's
// environment; a process confined exactly like it (engine.NetdConfine)
// reads no ~/.ssh, writes and starts nothing, and connects to no unix
// socket: ssh agent, D-Bus, the container engine's.
func netdCage(t *testing.T, pid int, run string) {
	child := netdChild(pid)
	proc := func(name string) string {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", child, name))
		if err != nil {
			t.Fatalf("netd %d has no caged half: %v", pid, err)
		}
		return string(b)
	}
	if cl := proc("cmdline"); !strings.Contains(cl, "\x00netd-caged\x00") || strings.Contains(cl, "--engine") {
		t.Errorf("the caged netd is %q", cl)
	}
	if env := proc("environ"); strings.Contains(env, "SSH_AUTH_SOCK") || strings.Contains(env, "DBUS") || strings.Contains(env, "HOME=") {
		t.Errorf("the caged netd's environment: %q", env)
	}
	if st := proc("status"); !strings.Contains(st, "NoNewPrivs:\t1") || !strings.Contains(st, "Seccomp_filters:\t2") {
		t.Errorf("the caged netd's status:\n%s", st)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not in dir: under a long TMPDIR its path is over a socket's 107 bytes.
	sockDir, err := os.MkdirTemp(filepath.Dir(live.run), "vmcl-"+live.id+"-sock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	own := filepath.Join(sockDir, "s") // an agent, if the host has none
	ln, err := net.Listen("unix", own)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	socks := []string{own}
	for _, s := range []string{os.Getenv("SSH_AUTH_SOCK"), fmt.Sprintf("/run/user/%d/bus", os.Getuid()), "/run/dbus/system_bus_socket",
		"/var/run/docker.sock", fmt.Sprintf("/run/user/%d/podman/podman.sock", os.Getuid())} {
		// Only those this user reaches: the cage is what stops it.
		if c, err := net.Dial("unix", s); err == nil {
			c.Close()
			socks = append(socks, s)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := engine.NetdCageCommand(engine.NetdConfine(filepath.Join(run, "netd-files")), live.bin, nil)
	argv[len(argv)-1] = self // the probe in netd's place
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), netdCageEnv+"="+dir, netdCageSockEnv+"="+strings.Join(socks, ":"))
	out, err := cmd.CombinedOutput()
	t.Logf("%s:\n%s", strings.Join(argv, " "), indent(string(out)))
	if err != nil {
		t.Fatalf("confined probe: %v", err)
	}
	want := []string{"list ~/.ssh: permission denied", "read a key: permission denied", "write: permission denied", "exec: operation not permitted"}
	for _, s := range socks {
		want = append(want, "connect "+s+": operation not permitted")
	}
	if got := strings.TrimSpace(string(out)); got != strings.Join(want, "\n") {
		t.Errorf("confined as netd:\n%s\nwant:\n%s", indent(got), indent(strings.Join(want, "\n")))
	}
}

// netdChild is the caged half of the netd whose keeper is pid, 0 if none.
func netdChild(pid int) int {
	kids, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	for _, k := range kids {
		b, _ := os.ReadFile(k)
		if f := strings.Fields(string(b)); len(f) > 0 {
			n, _ := strconv.Atoi(f[0])
			return n
		}
	}
	return 0
}

// killVMNetd: the netd of the filtered vm m, killed (either half, idle and
// while the guest sends and receives as fast as it can), comes back without a
// stop: the same boot, ssh, the rules, and a switch until stop.
func killVMNetd(t *testing.T, m *machine) {
	boot := m.bootID(t)
	kill := func(t *testing.T, caged bool) {
		t.Helper()
		pid := m.pidOf("netd.pid")
		victim := pid
		if caged {
			victim = netdChild(pid)
		}
		if victim == 0 || !pidAlive(victim) {
			t.Fatalf("no netd to kill: %d of %d", victim, pid)
		}
		mark := m.bridgeMark()
		t0 := time.Now()
		syscall.Kill(victim, syscall.SIGKILL)
		waitUntil(t, 2*time.Minute, "a new netd", func() (bool, string) {
			n := m.pidOf("netd.pid")
			return n != 0 && n != pid && pidAlive(n), fmt.Sprintf("netd %d", n)
		})
		m.sshBack(t, time.Minute)
		t.Logf("ssh back %v after the kill", time.Since(t0).Round(100*time.Millisecond))
		m.waitBridge(t, mark, time.Minute, `its network \(netd\) was gone.*: started it again`)
		if got := m.bootID(t); got != boot {
			t.Errorf("another boot: %s, was %s", got, boot)
		}
	}
	works := func(t *testing.T) {
		t.Helper()
		if ok, _ := hostOnline(); !ok {
			return
		}
		if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
			t.Errorf("%s: %s", allowedURL(), out)
		}
		if code, out := curl(t, m, "", cfg.denied); okCode(code) {
			t.Errorf("%s, which no rule allows: %s", cfg.denied, out)
		}
	}
	// The filtered checks before leave a rule for all of the internet.
	saveRules(t, m, []string{allowedRule()})
	works(t)
	// Few kills: the bridge waits longer before each start (netdRetry).
	t.Run("keeper", func(t *testing.T) {
		kill(t, false)
		works(t)
	})
	for _, half := range []string{"keeper", "caged"} {
		// The guest's sends fill QEMU's socket: a half sent packet must not
		// outlive the connection.
		t.Run(half+"-busy", func(t *testing.T) {
			for _, c := range []string{"cat /dev/zero", "cat > /dev/null"} {
				cmd := exec.Command("ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=2", m.alias(), c)
				cmd.Env = m.env
				if strings.HasSuffix(c, "null") {
					zero, err := os.Open("/dev/zero")
					if err != nil {
						t.Fatal(err)
					}
					defer zero.Close()
					cmd.Stdin = zero
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { cmd.Process.Kill(); cmd.Wait() }()
			}
			time.Sleep(3 * time.Second)
			kill(t, half == "caged")
			works(t)
		})
	}
	t.Run("until-stop", func(t *testing.T) {
		m.must(t, cmdTimeout, "setup", "network=internet-until-stop")
		kill(t, false)
		if us := m.statusJSON(t).NetworkUntilStop; us == nil || us.Mode != "internet" {
			t.Errorf("the switch until stop is gone with netd: %+v", us)
		}
		m.must(t, cmdTimeout, "setup", "network=filtered")
		works(t)
	})
}
