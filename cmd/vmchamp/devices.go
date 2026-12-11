package main

// The setting devices while a machine runs: the bridge plugs the host's
// USB devices in and out (watchDevices), and records what the machine
// has for vmchamp status (devicesLine).

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// devicesEvery is how often the bridge looks at the host's USB devices
// and the setting; devicesRepair how often it syncs even when nothing
// changed (a vm that rebooted inside, a node the machine removed).
var devicesEvery, devicesRepair = 2 * time.Second, 30 * time.Second

// deviceState is one entry of the setting as the machine has it.
type deviceState struct {
	Spec  string `json:"spec"`
	Title string `json:"title,omitempty"`
	// State: "attached", or why not ("not plugged in", "no access …").
	State string `json:"state"`
}

// watchDevices keeps the running machine's USB devices those the setting
// devices picks (usb.Pick) until ctx ends. Each change goes to the log
// (say), a device that cannot be plugged in also to the user (notice),
// once.
func watchDevices(ctx context.Context, b engine.Backend, p *project.Project, notice func(title, body string) (string, string), say func(string, ...any)) {
	file, err := p.DevicesFile()
	if err != nil {
		say("devices: %v", err)
		return
	}
	defer os.Remove(file)
	var last string
	var lastSync time.Time
	told := map[string]string{}
	t := time.NewTicker(devicesEvery)
	defer t.Stop()
	for {
		specs := projectDevices(p)
		devs, _ := usb.Scan(usb.SysRoot)
		all := usb.Pick(specs, devs)
		picks := slices.Clone(all)
		// Only what this user may open, on every backend: a rootful
		// engine could open the rest, but the machine gets what its
		// user could hand over (deviceStates says why not).
		for i, m := range picks {
			if m.Device != nil && !usb.Usable(*m.Device) {
				picks[i].Device, picks[i].NoAccess = nil, true
			}
		}
		key := picksKey(picks)
		if len(specs) > 0 || last != "" {
			if key != last || time.Since(lastSync) >= devicesRepair {
				r, err := engine.SyncUSB(ctx, b, p.VM(), picks, p.UID, p.GID)
				lastSync = time.Now()
				states := deviceStates(all, picks, r, err)
				writeDeviceStates(file, states, say)
				if key != last {
					if len(states) == 0 {
						say("devices: none picked any more, the machine has none")
					}
					for _, st := range states {
						say("device %s (%s): %s", st.Spec, st.Title, st.State)
					}
				}
				for _, st := range states {
					if st.State != "attached" && st.State != "not plugged in" && told[st.Spec] != st.State {
						told[st.Spec] = st.State
						if notice != nil {
							notice("vmchamp · "+p.Name, "USB device "+cmpTitle(st)+": "+st.State)
						}
					}
				}
				last = key
				if len(specs) == 0 {
					last = ""
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// picksKey tells picks apart by what a sync does with them: each entry,
// its device's node, and why it has none.
func picksKey(picks []usb.Match) string {
	var b strings.Builder
	for _, m := range picks {
		b.WriteString(m.Spec.String() + "=" + m.Why())
		if m.Device != nil {
			b.WriteString(m.Device.Node() + "@" + m.Device.Port)
		}
		b.WriteByte(';')
	}
	return b.String()
}

func cmpTitle(st deviceState) string {
	if st.Title != "" {
		return st.Title
	}
	return st.Spec
}

// deviceStates is what each pick came to after a sync.
// all are the picks as usb.Pick made them (for the devices' names),
// picks those the sync took.
func deviceStates(all, picks []usb.Match, r engine.USBSync, err error) []deviceState {
	var sts []deviceState
	for i, m := range picks {
		st := deviceState{Spec: m.Spec.String(), State: m.Why()}
		if all[i].Device != nil {
			st.Title = all[i].Device.Title()
		}
		if m.Device != nil {
			d := *m.Device
			switch {
			case errors.Is(err, engine.ErrNoUSBController):
				st.State = "comes with the next start, the machine has no USB controller yet"
			case err != nil:
				st.State = "not attached: " + err.Error()
			default:
				st.State = "attached"
				if e := r.Failed[d.Node()]; e != nil {
					st.State = "not attached: " + e.Error()
				}
			}
		}
		sts = append(sts, st)
	}
	return sts
}

// writeDeviceStates records sts for vmchamp status.
func writeDeviceStates(file string, sts []deviceState, say func(string, ...any)) {
	b, _ := json.Marshal(sts)
	if err := fsutil.WriteFile(file, b, 0o600); err != nil {
		say("devices: recording: %v", err)
	}
}

// projectDevices are the setting devices of p (none if its settings do
// not read).
func projectDevices(p *project.Project) []usb.Spec {
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return nil
	}
	return s.DeviceSpecs()
}

// devicesLine is vmchamp status's line of the setting devices, a line
// per device: each with what the running machine has of it (the bridge's
// record) as an aside, or only the entries when it is not running.
func devicesLine(p *project.Project, s *settings.Settings, running bool) string {
	specs := s.DeviceSpecs()
	if len(specs) == 0 {
		return ""
	}
	var sts []deviceState
	if file, err := p.DevicesFile(); err == nil && running {
		if b, err := os.ReadFile(file); err == nil {
			json.Unmarshal(b, &sts)
		}
	}
	var ws []string
	for _, sp := range specs {
		w := sp.String()
		if i := slices.IndexFunc(sts, func(st deviceState) bool { return st.Spec == sp.String() }); i >= 0 {
			w = cmpTitle(sts[i]) + ui.Aside(sts[i].State)
		}
		ws = append(ws, w)
	}
	return strings.Join(ws, "\n")
}

// usableNodes are the host nodes of the plugged-in devices specs pick
// that the user may open (what a rootless engine's new container gets).
func usableNodes(specs []usb.Spec) []string {
	devs, _ := usb.Scan(usb.SysRoot)
	var ns []string
	for _, m := range usb.Pick(specs, devs) {
		if m.Device != nil && usb.Usable(*m.Device) {
			ns = append(ns, m.Device.Node())
		}
	}
	return ns
}
