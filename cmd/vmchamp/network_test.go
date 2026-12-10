package main

import (
	"context"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestUntilStopText(t *testing.T) {
	if got := untilStopText("internet", "filtered", false); got != "internet (until stop, then filtered)" {
		t.Errorf("got %q", got)
	}
	for d, want := range map[time.Duration]string{
		30 * time.Second:            "1 min",
		-time.Second:                "1 min",
		time.Minute:                 "1 min",
		6*time.Minute + time.Second: "7 min",
		59 * time.Minute:            "59 min",
		60 * time.Minute:            "1h 00 min",
		23*time.Hour + 4*time.Minute + 30*time.Second: "23h 05 min",
	} {
		if got := leftText(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	for d, want := range map[time.Duration]string{10 * time.Minute: "10m", time.Hour: "1h", 90 * time.Minute: "1h30m", 90 * time.Second: "1m30s"} {
		if got := durText(d); got != want {
			t.Errorf("durText %v: %q, want %q", d, got, want)
		}
	}
}

// Until stop Setup records the mode in force and the mode after; the
// host alias only if the mode in force reaches the host.
func TestWithUntilStop(t *testing.T) {
	m := &engine.Machine{Net: netd.Network{Subnet: netip.MustParsePrefix("10.0.7.0/24")}}
	mc := withUntilStop(plan.Machine{Network: "filtered", HostAlias: "x"}, m, "internet", "filtered")
	if mc.Network != "internet" || mc.NetworkAfter != "filtered" || mc.HostAlias != "" {
		t.Errorf("internet then filtered: %+v", mc)
	}
	mc = withUntilStop(plan.Machine{Network: "internet"}, m, "all", "internet")
	if mc.Network != "all" || mc.NetworkAfter != "internet" || mc.HostAlias != "10.0.7.254" {
		t.Errorf("all then internet: %+v", mc)
	}
	mc = withUntilStop(plan.Machine{Network: "internet"}, &engine.Machine{}, "all", "internet")
	if mc.Network != "all" || mc.HostAlias != "" {
		t.Errorf("no subnet known: %+v", mc)
	}
}

func networkProject(t *testing.T, text string) (*project.Project, *settings.Settings, string) {
	t.Helper()
	p := isolatedProject(t)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := settings.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return p, s, path
}

func savedNetwork(t *testing.T, path string) string {
	t.Helper()
	s, err := settings.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s.Network
}

func machine(state, network string) *engine.Machine {
	return &engine.Machine{Name: "vmchamp-p", Backend: engine.BackendContainer, State: state,
		Labels: map[string]string{engine.SettingLabel("network"): network}}
}

// The filter view's m offers the backend's modes on this host (no closed
// for a vm without vsock); none without settings, saying why.
func TestFilterModes(t *testing.T) {
	all := []string{"all", "internet", "filtered", "closed"}
	for _, c := range []struct {
		backend string
		vsock   bool
		want    []string
	}{{"container", false, all}, {"container", true, all}, {"vm", true, all}, {"vm", false, all[:3]}} {
		if got := backendNetworks(c.backend, c.vsock); !slices.Equal(got, c.want) {
			t.Errorf("%s vsock %t: %v", c.backend, c.vsock, got)
		}
	}
	p, _, path := networkProject(t, "backend = \"container\"\nnetwork = \"filtered\"\n")
	if modes, why := filterModes(p); !slices.Equal(modes, all) || why != "" {
		t.Errorf("docker: %v %q", modes, why)
	}
	os.Remove(path)
	if modes, why := filterModes(p); modes != nil || !strings.Contains(why, "no settings yet") {
		t.Errorf("no settings: %v %q", modes, why)
	}
}

// A change for a stopped or missing machine is saved for the next start;
// so is a switch into or out of closed, which cannot apply live.
func TestNetworkSetNotLive(t *testing.T) {
	ctx := context.Background()
	p, s, path := networkProject(t, "backend = \"container\"\nnetwork = \"filtered\"\n")
	for _, m := range []*engine.Machine{nil, machine("exited", "filtered")} {
		for _, mode := range []string{"internet", "closed", "filtered"} {
			if err := networkSet(ctx, termOut(), p, s, m, mode); err != nil {
				t.Fatalf("%s: %v", mode, err)
			}
			if got := savedNetwork(t, path); got != mode {
				t.Errorf("saved %s, want %s", got, mode)
			}
		}
	}
	for own, mode := range map[string]string{"filtered": "closed", "closed": "internet"} {
		s.Network = own
		if err := saveSettings(p, s); err != nil {
			t.Fatal(err)
		}
		if err := networkSet(ctx, termOut(), p, s, machine("running", own), mode); err != nil {
			t.Errorf("%s → %s while running: %v", own, mode, err)
		}
		if got := savedNetwork(t, path); got != mode {
			t.Errorf("%s → %s while running: setting %s, want it saved for the next start", own, mode, got)
		}
	}
	if err := networkSet(ctx, termOut(), p, s, nil, "bogus"); err == nil {
		t.Error("network bogus: no error")
	}
}

// Until stop needs a running machine that can switch live; the setting
// is never changed.
func TestUntilStopRefused(t *testing.T) {
	ctx := context.Background()
	p, s, path := networkProject(t, "backend = \"container\"\nnetwork = \"filtered\"\n")
	for _, c := range []struct {
		m    *engine.Machine
		mode string
		msg  string
	}{
		{nil, "internet", "does not run"},
		{machine("exited", "filtered"), "internet", "does not run"},
		{machine("running", "closed"), "internet", "cannot switch to internet (the container has no netd in network closed)"},
		{machine("running", "filtered"), "bogus", "has no network bogus"},
	} {
		err := untilStopSet(ctx, quietOut(io.Discard), p, s, c.m, c.mode)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%+v: %v, want %q", c.m, err, c.msg)
		}
		if got := savedNetwork(t, path); got != "filtered" {
			t.Errorf("the setting changed to %s", got)
		}
	}
}

// The network lines fit 77 columns for an 8-char name and keep the
// modes and the way back.
func TestNetworkLinesFit(t *testing.T) {
	lines := map[string][]string{
		untilStopSetText("notesapp", "filtered", "internet", "filtered"):      {"filtered → internet until stop", "then filtered again"},
		untilStopEndedText("notesapp", "internet", "filtered"):                {"internet → filtered now", "until stop ended"},
		networkSavedText("notesapp", "internet", "filtered", "vmchamp start"): {"internet → filtered saved", "next start: vmchamp start"},
		networkSavedText("notesapp", "internet", "filtered", ""):              {"internet → filtered saved", "applies at the next start"},
	}
	for line, want := range lines {
		line = ui.Plain(line)
		if n := utf8.RuneCountInString(line); n > 77 {
			t.Errorf("%d columns: %q", n, line)
		}
		for _, w := range want {
			if !strings.Contains(line, w) {
				t.Errorf("%q lacks %q", line, w)
			}
		}
	}
}
