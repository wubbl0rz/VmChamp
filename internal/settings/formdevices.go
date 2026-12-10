package settings

import (
	"slices"
	"strconv"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// DevicesWhyNot says why s's machine cannot take USB devices on h; ""
// when it can. Rootless engines cannot: their machine's root may not
// make a device node, and a node bound in at creation is stale once the
// device is plugged in again.
func DevicesWhyNot(s *Settings, h Host) string {
	if engine.CapsOf(s.Backend).Kind == engine.KindContainer && h.EngineCaps.Rootless {
		return "not on a rootless engine: take backend vm or a rootful engine"
	}
	return ""
}

// devicesRow is the form's row of the setting devices: a Sub of the
// host's USB devices to search (ui.Row.Find), each yes or no, and below
// them those the settings name that are not plugged in. A device this
// user may not open still shows, with why: setup offers the udev rule
// that gives it (DevicesToGive).
func devicesRow(s *Settings, h Host) ui.Row {
	var sub []ui.Row
	for _, d := range h.USB {
		sub = append(sub, deviceRow(s, h, d))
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
		Locked: func() string {
			if why := DevicesWhyNot(s, h); why != "" && s.Devices == "" {
				return why
			}
			if len(sub) == 0 {
				return "no USB devices on this host"
			}
			return ""
		},
		Sub: sub,
	}
}

// deviceRow is host device d: on when an entry of s names it.
func deviceRow(s *Settings, h Host, d usb.Device) ui.Row {
	on := func() bool {
		return slices.ContainsFunc(s.DeviceSpecs(), func(sp usb.Spec) bool { return sp.Matches(d) })
	}
	return ui.Row{
		Label: d.Title(),
		Value: func() string { return yesNo(on()) },
		Note: func() string {
			n := d.ID()
			if d.Serial != "" {
				n += " " + d.Serial
			}
			if d.Class != "" {
				n += " · " + d.Class
			}
			if !h.USBUsable[d.Port] {
				n += " · not yours on this host: setup offers to give it to you"
			}
			return n
		},
		Move: func(int) {
			specs := s.DeviceSpecs()
			if on() {
				specs = slices.DeleteFunc(specs, func(sp usb.Spec) bool { return sp.Matches(d) })
			} else {
				specs = append(specs, d.Spec())
			}
			s.Devices = usb.FormatList(specs)
		},
		Ends: func() (bool, bool) { return yesNoEnds(on()) },
	}
}

// specRow is an entry of s that names no plugged-in device: it can only
// go.
func specRow(s *Settings, sp usb.Spec) ui.Row {
	on := func() bool { return slices.Contains(s.DeviceSpecs(), sp) }
	return ui.Row{
		Label: sp.String(),
		Value: func() string { return yesNo(on()) },
		Note:  func() string { return "not plugged in: comes when it is" },
		Move: func(int) {
			specs := s.DeviceSpecs()
			if on() {
				specs = slices.DeleteFunc(specs, func(x usb.Spec) bool { return x == sp })
			} else {
				specs = append(specs, sp)
			}
			s.Devices = usb.FormatList(specs)
		},
		Ends: func() (bool, bool) { return yesNoEnds(on()) },
	}
}

// DevicesToGive are the entries of s whose plugged-in device the user
// may not open on h: setup offers a udev rule (usb.SpecRule) for each.
func DevicesToGive(s *Settings, h Host) []usb.Spec {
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
	h.USB, _ = usb.Scan(usb.SysRoot)
	h.USBUsable = map[string]bool{}
	for _, d := range h.USB {
		h.USBUsable[d.Port] = usb.Usable(d)
	}
}
