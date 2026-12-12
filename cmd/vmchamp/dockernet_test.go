package main

import (
	"context"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The machine's pools avoid the host's networks and its own; the guest tool
// gets those that touch its pools, and --boot only when this start
// booted it.
func TestNetPoolsArgv(t *testing.T) {
	p := netip.MustParsePrefix
	m := &engine.Machine{Net: netd.Network{Subnet: p("10.0.3.0/24")}}
	taken := netPoolsTaken(m, []netip.Prefix{p("10.123.0.0/24")})
	got := netPoolsArgv(taken, true)
	want := []string{"/.vmchamp/vmchamp", "internal", "guest", "netpools", "--boot", "10.123.0.0/24"}
	if !slices.Equal(got, want) {
		t.Errorf("argv %q, want %q", got, want)
	}
	if got := netPoolsArgv(netPoolsTaken(&engine.Machine{}, nil), false); slices.Contains(got, "--boot") || len(got) != 4 {
		t.Errorf("argv %q", got)
	}
}

// vmchamp status warns only when the host leaves no pool, and only with
// docker or podman.
func TestNetPoolsDetail(t *testing.T) {
	p := netip.MustParsePrefix
	if d := netPoolsDetail([]string{"docker"}, []netip.Prefix{p("10.123.7.0/24"), p("172.17.0.0/16")}); d != "" {
		t.Errorf("a free pool: %q", d)
	}
	vpn := []netip.Prefix{p("10.0.0.0/8")}
	if d := netPoolsDetail([]string{"build", "mise"}, vpn); d != "" {
		t.Errorf("without docker: %q", d)
	}
	for _, f := range []string{"docker", "podman"} {
		if d := netPoolsDetail([]string{f}, vpn); !strings.Contains(d, "10.123.0.0-10.127.0.0/16") {
			t.Errorf("%s: %q", f, d)
		}
	}
}

// The host's other networks (LAN, VPN) never reach the machine's argv:
// only what of them lies in the pools (audit2 MSC-5).
func TestNetPoolsTakenOnlyPools(t *testing.T) {
	p := netip.MustParsePrefix
	m := &engine.Machine{Net: netd.Network{Subnet: p("10.0.3.0/24")}}
	lan := []netip.Prefix{p("192.168.178.0/24"), p("172.20.0.0/16"), p("10.125.4.1/24"), p("10.124.0.0/15"), p("fd00::/64")}
	got := netPoolsTaken(m, lan)
	want := []netip.Prefix{p("10.125.4.0/24"), p("10.124.0.0/16"), p("10.125.0.0/16")}
	if !slices.Equal(got, want) {
		t.Errorf("taken %v, want %v", got, want)
	}
	// A VPN over all of 10/8: every pool, nothing more.
	if got := netPoolsTaken(m, []netip.Prefix{p("10.0.0.0/8")}); !slices.Equal(got, guest.NetPools) {
		t.Errorf("10/8: %v", got)
	}
}

// netpools' lines are the machine's words: one plain line each, no
// hidden text, bidi or colour posing as vmchamp's own (audit2 MSC-4).
func TestNetPoolsReportCleans(t *testing.T) {
	var b strings.Builder
	task := ui.NewQuietTask("x", time.Now(), &b)
	netPoolsReport(task, guest.NetPoolsWarn+"pools \x1b[8mhidden\x1b[0m \u202eevil\x1b]52;c;eA==\a\n"+
		guest.NetPoolsNote+"a\rb "+strings.Repeat("x", 2000)+"\nnot ours\n", "")
	out := b.String()
	for _, bad := range []string{"\x1b", "\u202e", "\r", "not ours", strings.Repeat("x", 500)} {
		if strings.Contains(out, bad) {
			t.Errorf("%q in\n%q", bad, out)
		}
	}
	if !strings.Contains(out, "pools hidden evil") {
		t.Errorf("text lost: %q", out)
	}
}

// netpools that writes without end, or never ends: its output is capped
// and the start goes on after netPoolsWait (audit2 MSC-6).
func TestApplyNetPoolsBounded(t *testing.T) {
	oldWait := netPoolsWait
	netPoolsWait = 100 * time.Millisecond
	t.Cleanup(func() { netPoolsWait = oldWait })
	var wrote int
	t.Cleanup(engine.SwapBackend(floodBackend{wrote: &wrote}))
	var b strings.Builder
	task := ui.NewQuietTask("x", time.Now(), &b)
	done := make(chan struct{})
	go func() {
		defer close(done)
		applyNetPools(context.Background(), task, isolatedProject(t), []string{"docker"}, &engine.Machine{Name: "vmchamp-x", Backend: engine.BackendVM}, nil, false)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("applyNetPools still waits")
	}
	if wrote < 10<<20 || len(b.String()) > 2*netPoolsMax {
		t.Errorf("wrote %d, showed %d bytes", wrote, len(b.String()))
	}
}

// floodBackend's Exec writes 10 MiB of warnings, then waits for ctx.
type floodBackend struct {
	engine.VMBackend
	wrote *int
}

func (f floodBackend) Exec(ctx context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	line := []byte(guest.NetPoolsWarn + strings.Repeat("y", 1000) + "\n")
	for *f.wrote < 10<<20 {
		n, _ := o.Stdout.Write(line)
		*f.wrote += n
	}
	<-ctx.Done()
	return ctx.Err()
}
