package main

import (
	"context"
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

func TestParseNetworkFor(t *testing.T) {
	for in, want := range map[string]time.Duration{"1m": time.Minute, "10m": 10 * time.Minute, "1h30m": 90 * time.Minute, "24h": 24 * time.Hour, "90s": 90 * time.Second} {
		if got, err := parseNetworkFor(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for in, msg := range map[string]string{
		"10":    "not a duration",
		"ten":   "not a duration",
		"":      "not a duration",
		"30s":   "at least 1m",
		"0":     "at least 1m",
		"-5m":   "at least 1m",
		"24h1s": "at most 24h",
		"48h":   "at most 24h",
	} {
		if _, err := parseNetworkFor(in); err == nil || !strings.Contains(err.Error(), msg) || !strings.HasPrefix(err.Error(), "--for "+in+":") {
			t.Errorf("%q: %v, want %q", in, err, msg)
		}
	}
}

func TestTimedText(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 25, 0, 0, time.Local)
	st := netd.ModeState{Mode: "internet", Until: time.Date(2026, 12, 4, 14, 32, 0, 0, time.Local), After: "filtered"}
	if got := timedText(st, now, false); got != "internet until 14:32 (7 min left), then filtered" {
		t.Errorf("got %q", got)
	}
	if got := timedText(netd.ModeState{Mode: "filtered"}, now, false); got != "filtered" {
		t.Errorf("not timed: %q", got)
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

// During a timed switch Setup records the mode in force, its end and the
// mode after; the host alias if either reaches the host.
func TestWithTimed(t *testing.T) {
	m := &engine.Machine{Net: netd.Network{Subnet: netip.MustParsePrefix("10.0.7.0/24")}}
	until := time.Unix(1764855120, 0)
	mc := withTimed(plan.Machine{Network: "filtered", HostAlias: "x"}, m, netd.ModeState{Mode: "internet", Until: until, After: "filtered"})
	if mc.Network != "internet" || mc.NetworkUntil != 1764855120 || mc.NetworkAfter != "filtered" || mc.HostAlias != "10.0.7.254" {
		t.Errorf("internet then filtered: %+v", mc)
	}
	mc = withTimed(plan.Machine{Network: "internet"}, &engine.Machine{}, netd.ModeState{Mode: "all", Until: until, After: "internet"})
	if mc.Network != "all" || mc.HostAlias != "" {
		t.Errorf("no subnet known: %+v", mc)
	}
}

// networkProject is a project with settings text and their path.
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

// vmchamp network without a mode: the head line, then after a blank line
// the hint to start a machine that does not run.
func TestNetworkReport(t *testing.T) {
	p, s, _ := networkProject(t, "backend = \"container\"\nnetwork = \"filtered\"\n")
	for m, what := range map[*engine.Machine]string{nil: "no machine yet", machine("exited", "filtered"): "the machine does not run"} {
		var out strings.Builder
		networkReport(context.Background(), &out, p, s, m)
		head, rest, _ := strings.Cut(out.String(), "\n")
		if !strings.HasPrefix(head, p.Name+"  ") || !strings.HasPrefix(rest, "\nhint: "+what+"\n  vmchamp start") || !strings.HasSuffix(rest, " · starts it in this network\n") {
			t.Errorf("%s:\n%s", what, out.String())
		}
	}
}

// The modes the filter view's m offers: the backend's on this host (a
// vm without vsock has no closed); none without settings, saying why.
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

// A permanent change of a machine that does not run (or of none) is
// saved for its next start, closed too; so is one into or out of closed
// of a running machine (it cannot switch at once).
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

// --for: only a running machine, never closed, not its own mode; the
// setting stays either way.
func TestNetworkForRefused(t *testing.T) {
	ctx := context.Background()
	p, s, path := networkProject(t, "backend = \"container\"\nnetwork = \"filtered\"\n")
	for _, c := range []struct {
		m    *engine.Machine
		mode string
		msg  string
	}{
		{nil, "internet", "does not run"},
		{machine("exited", "filtered"), "internet", "does not run"},
		{machine("running", "filtered"), "closed", "network closed has no network card or netd"},
		{nil, "closed", "network closed"},
		{machine("running", "filtered"), "filtered", "its own mode"},
		{machine("running", "closed"), "internet", "cannot switch to internet for a while"},
	} {
		err := networkFor(ctx, p, s, c.m, c.mode, 10*time.Minute)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%+v: %v, want %q", c.m, err, c.msg)
		}
		if got := savedNetwork(t, path); got != "filtered" {
			t.Errorf("the setting changed to %s", got)
		}
	}
}

// Without a machine or running, network says the setting and why.
func TestNetworkNowText(t *testing.T) {
	ctx := context.Background()
	s := &settings.Settings{Network: "filtered"}
	if got := networkNowText(ctx, s, nil, time.Now()); !strings.HasPrefix(got, "filtered") || !strings.Contains(got, "no machine") {
		t.Errorf("none: %q", got)
	}
	if got := networkNowText(ctx, s, machine("exited", "internet"), time.Now()); !strings.HasPrefix(got, "filtered") || !strings.Contains(got, "does not run") {
		t.Errorf("stopped: %q", got)
	}
	// Running without netd (closed): its own mode, and the setting's.
	if got := networkNowText(ctx, s, machine("running", "closed"), time.Now()); !strings.HasPrefix(got, "closed") || !strings.Contains(got, "the setting is filtered") {
		t.Errorf("running closed: %q", got)
	}
}

// network's lines fit 77 columns for a machine name of 8, and keep
// what they say: the modes, the end and the way back.
func TestNetworkLinesFit(t *testing.T) {
	until := time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local)
	lines := map[string][]string{
		networkForText("notesapp", "filtered", "internet", until, 90*time.Minute): {"internet until 09:00 (1h30m)", "then filtered again"},
		networkEndedText("notesapp", "internet", "filtered"):                      {"internet → filtered now", "timed switch ended early"},
		networkSavedText("notesapp", "internet", "filtered", "vmchamp start"):     {"internet → filtered saved", "next start: vmchamp start"},
		networkSavedText("notesapp", "internet", "filtered", ""):                  {"internet → filtered saved", "applies at the next start"},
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
