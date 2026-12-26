package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// RootlessDevices tells whether s's machine gets its devices only when it
// is made: a container on a rootless engine, which cannot make device
// nodes (engine.ErrUSBRecreate).
func RootlessDevices(s *Settings, h Host) bool {
	return engine.CapsOf(s.Backend).Kind == engine.KindContainer && h.EngineCaps.Rootless
}

// devicesRow is the form's row of the setting devices: a Sub of the
// host's USB devices to search (ui.Row.Find), each yes or no at the left
// (ui.Row.Lead), and below them those the settings name that are not
// plugged in. A device this user may not open shows as any other: setup
// asks on saving whether to add its access rule (DevicesWithoutAccess).
func devicesRow(s *Settings, h Host) ui.Row {
	cw := 0 // the class column: the details line up
	for _, d := range h.USB {
		cw = max(cw, len(d.Class))
	}
	var sub []ui.Row
	for _, d := range h.USB {
		sub = append(sub, deviceRow(s, d, cw))
	}
	var gone []ui.Row
	for _, sp := range s.DeviceSpecs() {
		if slices.ContainsFunc(h.USB, sp.Matches) {
			continue
		}
		gone = append(gone, specRow(s, sp))
	}
	if len(gone) > 0 {
		sub = append(append(sub, ui.Row{Heading: "not plugged in"}), gone...)
	}
	return ui.Row{
		Label: "devices",
		Find:  true,
		Value: func() string {
			n := len(s.DeviceSpecs())
			switch n {
			case 0:
				return "none"
			case 1:
				return "1 USB device"
			}
			return strconv.Itoa(n) + " USB devices"
		},
		Note: func() string {
			if RootlessDevices(s, h) {
				return "rootless engine: a device plugged in later needs vmchamp start --recreate"
			}
			return ""
		},
		Locked: func() string {
			if c := engine.CapsOf(s.Backend); c.Kind == engine.KindVM && !c.USB && s.Devices == "" {
				return "a vm gets no USB devices on this system"
			}
			if len(sub) == 0 {
				return "no USB devices on this host"
			}
			return ""
		},
		Sub: sub,
	}
}

// deviceRow is host device d: on when an entry of s names it. Its note
// is its ID, class (in cw columns) and serial: "0fcf:1009 serial s/n A1".
func deviceRow(s *Settings, d usb.Device, cw int) ui.Row {
	on := func() bool {
		return slices.ContainsFunc(s.DeviceSpecs(), func(sp usb.Spec) bool { return sp.Matches(d) })
	}
	note := d.ID()
	if cw > 0 {
		note += " " + fmt.Sprintf("%-*s", cw, d.Class)
	}
	if d.Serial != "" {
		note += " s/n " + d.Serial
	}
	note = strings.TrimRight(note, " ")
	if l := usb.Limit(d); l != "" {
		note += " · " + l
	}
	return ui.Row{
		Label:  d.Title(),
		Value:  func() string { return yesNo(on()) },
		Values: yesNoValues,
		Lead:   true,
		Note:   func() string { return note },
		Move: func(int) {
			specs := s.DeviceSpecs()
			if on() {
				specs = slices.DeleteFunc(specs, func(sp usb.Spec) bool { return sp.Matches(d) })
			} else {
				specs = append(specs, d.Spec())
			}
			s.Devices = usb.FormatList(specs)
		},
	}
}

// specRow is an entry of s that names no plugged-in device: it can only
// go.
func specRow(s *Settings, sp usb.Spec) ui.Row {
	on := func() bool { return slices.Contains(s.DeviceSpecs(), sp) }
	return ui.Row{
		Label:  sp.String(),
		Value:  func() string { return yesNo(on()) },
		Values: yesNoValues,
		Lead:   true,
		Note:   func() string { return "comes when plugged in" },
		Move: func(int) {
			specs := s.DeviceSpecs()
			if on() {
				specs = slices.DeleteFunc(specs, func(x usb.Spec) bool { return x == sp })
			} else {
				specs = append(specs, sp)
			}
			s.Devices = usb.FormatList(specs)
		},
	}
}

// DevicesWithoutAccess are the entries of s whose plugged-in device the user
// may not open on h: setup offers a udev rule (usb.SpecRule) for each.
func DevicesWithoutAccess(s *Settings, h Host) []usb.Spec {
	var sp []usb.Spec
	for _, m := range usb.Pick(s.DeviceSpecs(), h.USB) {
		if m.Device != nil && !h.USBUsable[m.Device.Port] {
			sp = append(sp, m.Spec)
		}
	}
	return sp
}

// detectUSB fills h's USB devices and which this user may open.
func (h *Host) detectUSB() {
	h.USB, _ = usb.Host()
	h.USBUsable = map[string]bool{}
	for _, d := range h.USB {
		h.USBUsable[d.Port] = usb.Usable(d)
	}
}

// SavedDeviceSpecs are the devices the saved settings of all projects
// pick, peeked: settings that fail to load (a backend not here) still
// count. Another VMCHAMP_DIR's projects are not seen.
func SavedDeviceSpecs() []usb.Spec {
	dir, err := project.SettingsDir()
	if err != nil {
		return nil
	}
	confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
	var named []usb.Spec
	for _, c := range confs {
		if b, err := os.ReadFile(c); err == nil {
			named = append(named, (&Settings{Devices: Peek(b, "devices")}).DeviceSpecs()...)
		}
	}
	return named
}
