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
	"testing"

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
	child := 0
	kids, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	for _, k := range kids {
		b, _ := os.ReadFile(k)
		if f := strings.Fields(string(b)); len(f) > 0 {
			child, _ = strconv.Atoi(f[0])
		}
	}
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
	own := filepath.Join(dir, "s") // an agent, if the host has none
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
