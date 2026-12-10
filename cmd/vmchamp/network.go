package main

// The network mode changes only by vmchamp setup (network=MODE, the form's
// row): saved, and a running machine switches live where it can
// (networkSet). network=internet-until-stop and all-until-stop switch a
// running machine's netd alone (networkUntilStop): the setting and the
// machine's record keep their mode, so its next start has that one again.

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

var networkModes = []string{engine.NetAll, engine.NetClosed, engine.NetFiltered, engine.NetInternet}

var networkModeDescs = map[string]string{
	engine.NetAll:      "the internet, the LAN and the host",
	engine.NetClosed:   "no network (applies at the next start)",
	engine.NetFiltered: "only what the network rules allow",
	engine.NetInternet: "the internet, not the LAN or the host",
}

// netOut is where a network switch reports; quiet drops the spinner and
// phases (tests).
type netOut struct {
	w     io.Writer
	quiet bool
}

func termOut() netOut { return netOut{w: os.Stdout} }

func quietOut(w io.Writer) netOut { return netOut{w: w, quiet: true} }

func (o netOut) task(name string) *ui.Task {
	if o.quiet {
		return ui.NewQuietTask(name, time.Now(), o.w)
	}
	return ui.NewTask(name, time.Now())
}

// switchNetwork is vmchamp setup network=MODE.
func switchNetwork(ctx context.Context, o netOut, p *project.Project, mode string) error {
	engine.SetLockOwner("setup " + p.Name)
	s, m, err := networkOf(ctx, p)
	if err != nil {
		return err
	}
	return networkSet(ctx, o, p, s, m, mode)
}

// networkOf returns p's settings (required) and its machine (nil: none).
func networkOf(ctx context.Context, p *project.Project) (*settings.Settings, *engine.Machine, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, nil, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return nil, nil, err
	}
	if s == nil {
		return nil, nil, noSettingsYet(p)
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err != nil {
		return nil, nil, err
	}
	return s, m, nil
}

func startCommand(p *project.Project) string {
	switch {
	case p.Dir == "":
		return "vmchamp scratch" + machineOpt(p.Name)
	case otherProject(p) != "":
		return "vmchamp start" + machineOpt(p.Dir)
	}
	return "vmchamp start"
}

func noSettingsYet(p *project.Project) error {
	return fmt.Errorf("%s has no settings yet: %s", p.Name, setupCommand(p))
}

func setupCommand(p *project.Project) string {
	switch {
	case p.Dir == "":
		return "vmchamp scratch" + machineOpt(p.Name)
	case otherProject(p) != "":
		return "vmchamp setup" + machineOpt(p.Dir)
	}
	return "vmchamp setup"
}

// untilStopNow is the mode running m's netd has in force when that is not
// m's own (a switch until it stops); "" otherwise.
func untilStopNow(ctx context.Context, m *engine.Machine) string {
	if m == nil || !m.Running() {
		return ""
	}
	if now, ok := netdState(ctx, m); ok && now != m.Labels[engine.SettingLabel("network")] {
		return now
	}
	return ""
}

// untilStopText: "internet (until stop, then filtered)".
func untilStopText(now, after string, color bool) string {
	return ui.Mode(now, color) + " (until stop, then " + ui.Mode(after, color) + ")"
}

// networkSet saves mode as p's setting and switches a running machine live
// where it can, ending a switch until stop; otherwise it applies at the
// next start.
func networkSet(ctx context.Context, o netOut, p *project.Project, s *settings.Settings, m *engine.Machine, mode string) error {
	if err := backendHas(s, mode); err != nil {
		return err
	}
	running := m != nil && m.Running()
	own := ""
	if m != nil {
		own = m.Labels[engine.SettingLabel("network")]
	}
	from := s.Network
	if s.Network != mode {
		s.Network = mode
		if err := saveSettings(p, s); err != nil {
			return err
		}
	}
	if running && own != mode {
		if ok, why := engine.LiveNetwork(m, mode); !ok {
			fmt.Fprintln(o.w, networkSavedText(p.Name, own, mode, ""))
			ui.Problem(ui.Problems(o.w), ui.KindHint, "not at once: "+why, restartCmd(hereOpt(p)))
			return nil
		}
	}
	if !running {
		if from == mode {
			fmt.Fprintf(o.w, "%s  network %s already %s %s\n", ui.Bold(p.Name), ui.Mode(mode, ui.Color()), ui.Dim("·"), ui.Dim("the setting"))
			return nil
		}
		fmt.Fprintln(o.w, networkSavedText(p.Name, from, mode, startCommand(p)))
		return nil
	}
	if own != mode {
		// netd at once, then Setup for the machine's own record.
		_, err := setupNetworkNow(ctx, o, p, s)
		return err
	}
	if untilStopNow(ctx, m) != "" {
		return liveChange(ctx, o, p, s, func(task *ui.Task, m *engine.Machine) (bool, error) {
			now := untilStopNow(ctx, m)
			if now == "" {
				return false, nil // ended meanwhile
			}
			task.Phase("ending the network %s until stop", now)
			if err := netdUntilStop(ctx, m, mode); err != nil {
				return false, err
			}
			task.Print(func(w io.Writer) {
				fmt.Fprintln(w, untilStopEndedText(p.Name, now, mode))
			})
			return true, nil
		})
	}
	if from != mode {
		fmt.Fprintf(o.w, "%s  %s saved %s the machine has it already\n", ui.Bold(p.Name), sizeChange("network", from, mode, ""), ui.Dim("·"))
		return nil
	}
	fmt.Fprintf(o.w, "%s  network %s already\n", ui.Bold(p.Name), ui.Mode(mode, ui.Color()))
	return nil
}

// networkUntilStop is vmchamp setup network=MODE-until-stop: p's running
// machine switches to mode in netd only, until it stops; the setting stays,
// so the next start has it again. The machine's own mode ends such a switch.
func networkUntilStop(ctx context.Context, o netOut, p *project.Project, mode string) error {
	engine.SetLockOwner("setup " + p.Name)
	s, m, err := networkOf(ctx, p)
	if err != nil {
		return err
	}
	return untilStopSet(ctx, o, p, s, m, mode)
}

func untilStopSet(ctx context.Context, o netOut, p *project.Project, s *settings.Settings, m *engine.Machine, mode string) error {
	if err := backendHas(s, mode); err != nil {
		return err
	}
	if m == nil || !m.Running() {
		return fmt.Errorf("%s does not run: network=%s-until-stop switches a running machine until it stops (%s first); network=%s saves it for every start", p.Name, mode, startCommand(p), mode)
	}
	own := m.Labels[engine.SettingLabel("network")]
	now := cmp.Or(untilStopNow(ctx, m), own)
	if now == mode {
		what := "until stop already"
		if mode == own {
			what = "already, its setting"
		}
		fmt.Fprintf(o.w, "%s  network %s %s\n", ui.Bold(p.Name), ui.Mode(mode, ui.Color()), what)
		return nil
	}
	if mode != own {
		if ok, why := engine.LiveNetwork(m, mode); !ok {
			return fmt.Errorf("%s runs in network %s: it cannot switch to %s (%s); %s saves it for the next start", p.Name, own, mode, why, setupCommand(p)+" network="+mode)
		}
	}
	return liveChange(ctx, o, p, s, func(task *ui.Task, m *engine.Machine) (bool, error) {
		own := m.Labels[engine.SettingLabel("network")]
		now := cmp.Or(untilStopNow(ctx, m), own)
		task.Phase("switching the network to %s until the machine stops", mode)
		if err := netdUntilStop(ctx, m, mode); err != nil {
			return false, err
		}
		task.Print(func(w io.Writer) {
			if mode == own {
				fmt.Fprintln(w, untilStopEndedText(p.Name, now, mode))
				return
			}
			fmt.Fprintln(w, untilStopSetText(p.Name, now, mode, s.Network))
		})
		return true, nil
	})
}

// networkSavedText: with start "" the caller prints a hint after it.
func networkSavedText(name, from, mode, start string) string {
	line := ui.Bold(name) + "  " + sizeChange("network", from, mode, "") + " saved"
	if start == "" {
		return line + ui.Aside("applies at the next start")
	}
	return line + ui.Aside("next start: ") + ui.Cyan(start)
}

func untilStopSetText(name, from, mode, after string) string {
	return fmt.Sprintf("%s  network %s → %s until stop, then %s again", ui.Bold(name), from, mode, after)
}

func untilStopEndedText(name, from, mode string) string {
	return fmt.Sprintf("%s  network %s → %s now, the switch until stop ended", ui.Bold(name), from, mode)
}

// backendHas checks the backend offers mode (a vm without vsock has no closed).
func backendHas(s *settings.Settings, mode string) error {
	if have := backendNetworks(s.Backend, engine.HasVsock()); !slices.Contains(have, mode) {
		return fmt.Errorf("the backend %s has no network %s here (it has %v)", s.Backend, mode, have)
	}
	return nil
}

func backendNetworks(backend string, vsock bool) []string {
	return engine.CapsOf(backend).Networks(vsock)
}

func saveSettings(p *project.Project, s *settings.Settings) error {
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	return s.Save(path, settingsWhere(p))
}

// withUntilStop sets mc to the mode now in force until the machine stops
// and the mode after (its next start's), with the host alias if now
// reaches the host.
func withUntilStop(mc plan.Machine, m *engine.Machine, now, after string) plan.Machine {
	mc.Network, mc.NetworkAfter = now, after
	mc.HostAlias = ""
	if (now == engine.NetAll || now == engine.NetFiltered) && m.Net.Valid() {
		mc.HostAlias = m.Net.HostAlias().String()
	}
	return mc
}

// --- kept until the timed rules (filter add --for) are gone ---

const (
	minNetworkFor = time.Minute
	maxNetworkFor = 24 * time.Hour
)

var networkForValues = []string{"5m", "10m", "30m", "1h"}

func parseNetworkFor(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	switch {
	case err != nil:
		return 0, fmt.Errorf("--for %s: not a duration; as 10m, 1h or 1h30m", s)
	case d < minNetworkFor:
		return 0, fmt.Errorf("--for %s: at least %s", s, "1m")
	case d > maxNetworkFor:
		return 0, fmt.Errorf("--for %s: at most %s", s, "24h")
	}
	return d, nil
}

// leftText rounds up to whole minutes, at least 1: "7 min", "1h 05 min".
func leftText(d time.Duration) string {
	mins := max(1, int((d+time.Minute-1)/time.Minute))
	if mins < 60 {
		return fmt.Sprintf("%d min", mins)
	}
	return fmt.Sprintf("%dh %02d min", mins/60, mins%60)
}

// durText is short: "10m", "1h30m".
func durText(d time.Duration) string {
	s := d.Round(time.Second).String()
	for _, z := range []string{"m0s", "h0m"} {
		if len(s) > len(z) && s[len(s)-len(z):] == z {
			s = s[:len(s)-len(z)+1]
		}
	}
	return s
}
