package netd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

func TestPorts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p, q := NewPorts(dir), NewPorts(dir) // two netds
	if p.Has(2222) {
		t.Fatal("claimed before a claim")
	}
	release, err := p.Claim(2222)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Has(2222) || !q.Has(2222) {
		t.Error("a claim not seen")
	}
	if q.Has(2223) {
		t.Error("another port claimed")
	}
	if _, err := q.Claim(2222); !errors.Is(err, errClaimed) {
		t.Errorf("claimed twice: %v", err)
	}
	// Looks take no lock: a claim after many still holds.
	for range 50 {
		q.Has(2222)
	}
	release()
	if p.Has(2222) {
		t.Error("claimed after its release")
	}
	if _, err := os.Stat(filepath.Join(dir, "2222")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("release left its file: %v", err)
	}
	// A file without a live netd (one killed) claims nothing, and a new
	// claim takes it over.
	if err := os.WriteFile(filepath.Join(dir, "2224"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p.Has(2224) {
		t.Error("a stale file claims its port")
	}
	release, err = q.Claim(2224)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !p.Has(2224) {
		t.Error("a claim over a stale file not seen")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "2224")); string(b) != strconv.Itoa(os.Getpid())+"\n" {
		t.Errorf("the claim's file says %q", b)
	}
}

// TestPortsAlso: a claim in the user's other registry dir counts too
// (a machine started while logind's dir was not there), a missing dir
// claims nothing; claims go to the first dir only (LC-3).
func TestPortsAlso(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	p := NewPorts(a, a, b, filepath.Join(b, "none"))
	other := NewPorts(b)
	release, err := other.Claim(2230)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Has(2230) {
		t.Error("a claim in the other dir not seen")
	}
	release()
	if p.Has(2230) {
		t.Error("claimed after its release")
	}
	release, err = p.Claim(2231)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := os.Stat(filepath.Join(a, "2231")); err != nil {
		t.Errorf("claimed not in the first dir: %v", err)
	}
	if NewPorts(b).Has(2231) || !NewPorts(b, a).Has(2231) {
		t.Error("the claim seen where it is not, or not where it is")
	}
}

// TestPortsProcess: a claim of another process holds while it lives,
// and ends with it, killed too.
func TestPortsProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPortsHelper$")
	cmd.Env = append(os.Environ(), "NETD_PORTS_HELPER="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdinPipe(); err != nil { // open: the helper waits on it
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "claimed\n" {
		t.Fatalf("helper: %q %v", line, err)
	}
	p := NewPorts(dir)
	if !p.Has(2222) {
		t.Fatal("another process's claim not seen")
	}
	if _, err := p.Claim(2222); !errors.Is(err, errClaimed) {
		t.Errorf("claimed what another process holds: %v", err)
	}
	cmd.Process.Signal(syscall.SIGKILL)
	cmd.Wait()
	if p.Has(2222) {
		t.Error("claimed after its process was killed")
	}
}

// TestPortsHelper is TestPortsProcess's other process.
func TestPortsHelper(t *testing.T) {
	dir := os.Getenv("NETD_PORTS_HELPER")
	if dir == "" {
		t.Skip("only as TestPortsProcess's helper")
	}
	if _, err := NewPorts(dir).Claim(2222); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println("claimed")
	bufio.NewReader(os.Stdin).ReadString('\n') // until killed
	os.Exit(0)
}

// TestHostAliasSSHPort: the host alias reaches the host's loopback but
// for the ssh forwards of all machines, another's and its own, also of
// one that starts while a dial is under way.
func TestHostAliasSSHPort(t *testing.T) {
	t.Parallel()
	ports := NewPorts(t.TempDir())
	echo := echoTCP(t)
	echoPort := uint16(echo.Addr().(*net.TCPAddr).Port)

	// Another machine's netd, with its ssh forward.
	other, err := New(Config{Policy: egress.Internet(), Network: testNet, Ports: ports})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	otherLocal := freeLocal(t, func(local string) error {
		return other.AddForward(Forward{Local: local, Guest: netip.AddrPortFrom(GuestIP, 22)})
	})
	otherPort := netip.MustParseAddrPort(otherLocal).Port()

	// A port claimed during the dial: a netd that started meanwhile.
	late := uint16(freePort(t))
	var lateRelease func()
	defer func() {
		if lateRelease != nil {
			lateRelease()
		}
	}()
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		if ap.Port() == late {
			r, err := ports.Claim(late)
			if err != nil {
				return nil, err
			}
			lateRelease = r
			ap = netip.AddrPortFrom(ap.Addr(), echoPort)
		}
		return dialNet(ctx, network, ap)
	}
	n, c, l := vm(t, Config{Policy: egress.All(), HostAlias: true, Ports: ports, Dial: dial})
	ownPort := netip.MustParseAddrPort(freeLocal(t, func(local string) error {
		return n.AddForward(Forward{Local: local, Guest: netip.AddrPortFrom(GuestIP, 22)})
	})).Port()
	if !ports.Has(ownPort) || !ports.Has(otherPort) {
		t.Fatal("the forwards' ports are not claimed")
	}
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, port := range []uint16{otherPort, ownPort, late} {
		ap := netip.AddrPortFrom(HostAlias, port)
		if gc, err := dialGuest(ctx, s, ap); err == nil {
			// Refused after the dial: the guest's connection was
			// completed (late) or not; either way nothing comes back.
			gc.SetDeadline(time.Now().Add(5 * time.Second))
			if _, rerr := gc.Read(make([]byte, 1)); rerr == nil {
				t.Errorf("%s: reached", ap)
			}
			gc.Close()
		}
		l.waitLog(t, "deny tcp "+ap.String()+": a forward of a vmchamp machine on the host (its ssh or vmchamp-forward)")
	}
	// The rest of the host's loopback: reached, as before.
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(HostAlias, echoPort))
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, gc)
	gc.Close()

	// A removed forward gives its port up.
	if err := other.RemoveForward(otherLocal); err != nil {
		t.Fatal(err)
	}
	if ports.Has(otherPort) {
		t.Error("the port of a removed forward is still claimed")
	}
	// Two netds cannot forward the same port.
	if err := other.AddForward(Forward{Local: fmt.Sprintf("127.0.0.1:%d", ownPort), Guest: netip.AddrPortFrom(GuestIP, 22)}); err == nil || !strings.Contains(err.Error(), "claimed") {
		t.Errorf("a second forward of a claimed port: %v", err)
	}
	n.Close()
	if ports.Has(ownPort) {
		t.Error("a closed Net's forward is still claimed")
	}
}

// Only TCP: an ssh forward is one; a UDP port of the same number is
// another.
func TestHostAliasSSHPortUDP(t *testing.T) {
	t.Parallel()
	ports := NewPorts(t.TempDir())
	release, err := ports.Claim(2222)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	n, err := New(Config{Policy: egress.All(), HostAlias: true, Ports: ports})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	ap := netip.AddrPortFrom(HostAlias, 2222)
	if _, ok := n.target(ap, "tcp"); ok {
		t.Error("tcp to a claimed port let through")
	}
	if to, ok := n.target(ap, "udp"); !ok || to != netip.MustParseAddrPort("127.0.0.1:2222") {
		t.Errorf("udp: %v %v", to, ok)
	}
	// Without the host alias (internet): the host alias is refused as
	// in the subnet, as before.
	n2, err := New(Config{Policy: egress.Internet(), Ports: ports})
	if err != nil {
		t.Fatal(err)
	}
	defer n2.Close()
	if _, ok := n2.target(ap, "tcp"); ok {
		t.Error("the host alias reached in internet")
	}
}
