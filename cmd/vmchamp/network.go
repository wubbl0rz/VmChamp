package main

// vmchamp network shows or changes the machine's network mode without
// questions. With --for the setting stays: netd switches back by itself at
// the deadline (netd.SwitchModeUntil), even if no vmchamp runs; a stop or
// start ends it early. The machine's record carries the end time, so its
// prompt and vmchamp-info need no update when it expires.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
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

const (
	minNetworkFor = time.Minute
	maxNetworkFor = 24 * time.Hour
)

var networkForValues = []string{"5m", "10m", "30m", "1h"}

func networkFlags() (*flag.FlagSet, *string, *string) {
	fl := newFlags("network")
	dur := fl.String("for", "", "switch for `DURATION` only (1m to 24h), then back")
	return fl, dur, machineFlag(fl)
}

func network(ctx context.Context, args []string) error {
	fl, durArg, machine := networkFlags()
	pos := parseInterspersed(fl, args)
	mode := ""
	if len(pos) > 0 && slices.Contains(networkModes, pos[0]) {
		mode, pos = pos[0], pos[1:]
	}
	if len(pos) > 0 {
		words := "network"
		if mode != "" {
			words += " " + mode
		}
		oldMachineArg(ctx, words, pos[0], pos[1:])
		commandError("network", "unexpected arguments %q (the mode is one of all, internet, filtered or closed)", pos)
	}
	var dur time.Duration
	if *durArg != "" {
		if mode == "" {
			commandError("network", "--for needs a mode, as in vmchamp network internet --for 10m")
		}
		var err error
		if dur, err = parseNetworkFor(*durArg); err != nil {
			commandError("network", "%v", err)
		}
	}
	p, err := target(ctx, *machine)
	if err != nil {
		return err
	}
	if mode != "" && dur == 0 {
		return switchNetwork(ctx, termOut(), p, mode)
	}
	engine.SetLockOwner("network " + p.Name)
	s, m, err := networkOf(ctx, p)
	if err != nil {
		return err
	}
	if mode == "" {
		networkReport(ctx, os.Stdout, p, s, m)
		return nil
	}
	return networkFor(ctx, p, s, m, mode, dur)
}

// netOut is where a network switch reports; quiet drops the spinner and
// phases for the filter view, which draws its own.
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

// switchNetwork is vmchamp network MODE; the filter view uses it too.
func switchNetwork(ctx context.Context, o netOut, p *project.Project, mode string) error {
	engine.SetLockOwner("network " + p.Name)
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

// networkReport is vmchamp network without a mode.
func networkReport(ctx context.Context, w io.Writer, p *project.Project, s *settings.Settings, m *engine.Machine) {
	fmt.Fprintln(w, ui.Bold(p.Name)+"  "+networkNowText(ctx, s, m, time.Now()))
	if m == nil || !m.Running() {
		what := "no machine yet"
		if m != nil {
			what = "the machine does not run"
		}
		ui.Problem(ui.Problems(w), ui.KindHint, what, startCommand(p)+" · starts it in this network")
	}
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

// networkNowText is the mode in force: netd's for a running machine, else
// the setting.
func networkNowText(ctx context.Context, s *settings.Settings, m *engine.Machine, now time.Time) string {
	color := ui.Color()
	switch {
	case m == nil:
		return ui.Mode(s.Network, color) + ui.Aside("no machine yet")
	case !m.Running():
		return ui.Mode(s.Network, color) + ui.Aside("the machine does not run")
	}
	own := m.Labels[engine.SettingLabel("network")]
	st, ok := netdState(ctx, m)
	if !ok {
		st = netd.ModeState{Mode: own}
	}
	text := timedText(st, now, color)
	if !st.Timed() && st.Mode != s.Network {
		text += ui.Aside("the setting is " + s.Network + ", applies at the next start")
	}
	return text
}

// timedText: "filtered", or "internet until 14:32 (7 min left), then filtered".
func timedText(st netd.ModeState, now time.Time, color bool) string {
	mode := ui.Mode(st.Mode, color)
	if !st.Timed() {
		return mode
	}
	return fmt.Sprintf("%s until %s (%s left), then %s", mode, st.Until.Local().Format("15:04"), leftText(st.Until.Sub(now)), ui.Mode(st.After, color))
}

// leftText rounds up to whole minutes, at least 1: "7 min", "1h 05 min".
func leftText(d time.Duration) string {
	mins := max(1, int((d+time.Minute-1)/time.Minute))
	if mins < 60 {
		return fmt.Sprintf("%d min", mins)
	}
	return fmt.Sprintf("%dh %02d min", mins/60, mins%60)
}

// networkSet saves mode as p's setting and switches a running machine live
// where it can, ending any timed switch; otherwise it applies at the next
// start.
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
	if st, ok := netdState(ctx, m); ok && st.Timed() {
		return liveChange(ctx, o, p, s, func(task *ui.Task, m *engine.Machine) (bool, error) {
			if st, ok := netdState(ctx, m); !ok || !st.Timed() {
				return false, nil // ended meanwhile
			}
			task.Phase("ending the timed network %s", st.Mode)
			if err := engine.EndTimedNetwork(ctx, m); err != nil {
				return false, err
			}
			task.Print(func(w io.Writer) {
				fmt.Fprintln(w, networkEndedText(p.Name, st.Mode, mode))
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

// networkFor switches the running machine to mode for dur; the setting stays.
func networkFor(ctx context.Context, p *project.Project, s *settings.Settings, m *engine.Machine, mode string, dur time.Duration) error {
	if mode == engine.NetClosed {
		return fmt.Errorf("--for: network closed has no network card or netd, a running machine cannot switch to it; %s saves it, then %s", setupCommand(p), restartCmd(hereOpt(p)))
	}
	if err := backendHas(s, mode); err != nil {
		return err
	}
	if m == nil || !m.Running() {
		return fmt.Errorf("%s does not run: --for switches a running machine for a while (vmchamp start%s first); without --for, vmchamp network%s %s saves it for the next start", p.Name, hereOpt(p), hereOpt(p), mode)
	}
	own := m.Labels[engine.SettingLabel("network")]
	if mode == own {
		return fmt.Errorf("%s is in network %s already, its own mode (vmchamp network%s %s ends a timed switch at once)", p.Name, own, hereOpt(p), own)
	}
	if ok, why := engine.LiveNetwork(m, mode); !ok {
		hint := ""
		if mode == engine.NetClosed || own == engine.NetClosed {
			hint = "; into or out of closed only " + setupCommand(p) + " and a new start"
		}
		return fmt.Errorf("%s runs in network %s: it cannot switch to %s for a while (%s)%s", p.Name, own, mode, why, hint)
	}
	return liveChange(ctx, termOut(), p, s, func(task *ui.Task, m *engine.Machine) (bool, error) {
		own := m.Labels[engine.SettingLabel("network")]
		// Whole seconds, as the machine's record stores them.
		until := time.Now().Add(dur).Truncate(time.Second)
		task.Phase("switching the network to %s until %s", mode, until.Format("15:04"))
		if err := engine.SwitchNetworkUntil(ctx, m, mode, until); err != nil {
			return false, err
		}
		task.Print(func(w io.Writer) {
			fmt.Fprintln(w, networkForText(p.Name, own, mode, until, dur))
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

func networkForText(name, own, mode string, until time.Time, dur time.Duration) string {
	return fmt.Sprintf("%s  network %s until %s (%s), then %s again by itself", ui.Bold(name), mode, until.Format("15:04"), durText(dur), own)
}

func networkEndedText(name, from, mode string) string {
	return fmt.Sprintf("%s  network %s → %s now, the timed switch ended early", ui.Bold(name), from, mode)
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

// withTimed sets mc to the timed switch st, with the host alias if either
// mode reaches the host.
func withTimed(mc plan.Machine, m *engine.Machine, st netd.ModeState) plan.Machine {
	mc.Network, mc.NetworkUntil, mc.NetworkAfter = st.Mode, st.Until.Unix(), st.After
	mc.HostAlias = ""
	viaAlias := func(mode string) bool { return mode == engine.NetAll || mode == engine.NetFiltered }
	if (viaAlias(st.Mode) || viaAlias(st.After)) && m.Net.Valid() {
		mc.HostAlias = m.Net.HostAlias().String()
	}
	return mc
}
