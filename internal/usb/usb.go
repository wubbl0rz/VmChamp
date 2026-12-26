// Package usb is the host's USB devices a machine may get (the setting
// devices): what the host has (Scan, from sysfs, no lsusb needed), the
// setting's entries (Spec: vendor:product, optionally :serial), which
// device an entry picks (Pick), and the udev rule that lets the user
// use a device (UdevRule).
//
// A machine gets only the devices its entries pick, one by one, never a
// bus or a hub. An entry picks a device only when exactly one plugged-in
// device matches it: two of the same model without a serial in the entry
// pick none (Pick says so), so a second stick of the same make never
// lands in a machine by surprise.
package usb

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Device is a USB device on the host, as sysfs shows it.
type Device struct {
	Bus, Addr       int    // busnum, devnum: /dev/bus/usb/BBB/DDD
	Port            string // sysfs name, e.g. "1-2.3"
	Vendor, Product uint16 // idVendor, idProduct
	Serial          string // "" none (or one Spec cannot hold)
	Maker, Name     string // manufacturer, product strings; "" none
	Class           string // what it is, from its interfaces: "serial", "hid", …
	// Disks are the disks macOS has of it ("disk4"): unmounted before a
	// machine gets the device. Always none on Linux.
	Disks []string
}

// Node is d's device node.
func (d Device) Node() string { return fmt.Sprintf("/dev/bus/usb/%03d/%03d", d.Bus, d.Addr) }

// ID is "vvvv:pppp".
func (d Device) ID() string { return fmt.Sprintf("%04x:%04x", d.Vendor, d.Product) }

// Spec is the entry that names d: with its serial if it has one.
func (d Device) Spec() Spec { return Spec{Vendor: d.Vendor, Product: d.Product, Serial: d.Serial} }

// Title is d as people know it: maker and name, else its ID.
func (d Device) Title() string {
	t := strings.TrimSpace(d.Maker + " " + d.Name)
	if d.Maker != "" && strings.HasPrefix(d.Name, d.Maker) {
		t = d.Name
	}
	return cmp.Or(t, "USB device "+d.ID())
}

// Spec is one entry of the setting devices: a device by vendor and
// product id, and by serial if given ("0fcf:1009", "0403:6010:FT1234").
type Spec struct {
	Vendor, Product uint16
	Serial          string
}

// String is s as the setting has it.
func (s Spec) String() string {
	id := fmt.Sprintf("%04x:%04x", s.Vendor, s.Product)
	if s.Serial != "" {
		id += ":" + s.Serial
	}
	return id
}

// Matches tells whether s names d.
func (s Spec) Matches(d Device) bool {
	return s.Vendor == d.Vendor && s.Product == d.Product && (s.Serial == "" || s.Serial == d.Serial)
}

// serialMax is the longest serial a Spec holds.
const serialMax = 64

// validSerial tells whether a serial goes into a Spec (and a udev rule)
// as it is: letters, digits and ._+-, up to serialMax.
func validSerial(s string) bool {
	if s == "" || len(s) > serialMax {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '+', c == '-':
		default:
			return false
		}
	}
	return true
}

// ParseSpec reads an entry: vvvv:pppp (hex) or vvvv:pppp:serial.
func ParseSpec(v string) (Spec, error) {
	v = strings.TrimSpace(v)
	parts := strings.SplitN(v, ":", 3)
	if len(parts) < 2 {
		return Spec{}, fmt.Errorf("device %q: vendor:product, as 0fcf:1009 (vmchamp setup lists them)", v)
	}
	var s Spec
	for i, p := range parts[:2] {
		n, err := strconv.ParseUint(p, 16, 16)
		if err != nil || len(p) != 4 {
			return Spec{}, fmt.Errorf("device %q: %q is not a 4-digit hex id", v, p)
		}
		if i == 0 {
			s.Vendor = uint16(n)
		} else {
			s.Product = uint16(n)
		}
	}
	if len(parts) == 3 {
		if !validSerial(parts[2]) {
			return Spec{}, fmt.Errorf("device %q: the serial takes letters, digits and ._+- (up to %d)", v, serialMax)
		}
		s.Serial = parts[2]
	}
	return s, nil
}

// ParseList reads the setting's value: entries by commas (or spaces),
// each once, in order; "" or "none" is none.
func ParseList(v string) ([]Spec, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "none" {
		return nil, nil
	}
	var ss []Spec
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		s, err := ParseSpec(f)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ss, s) {
			ss = append(ss, s)
		}
	}
	return ss, nil
}

// FormatList is ss as the setting has it: by commas.
func FormatList(ss []Spec) string {
	var ws []string
	for _, s := range ss {
		ws = append(ws, s.String())
	}
	return strings.Join(ws, ",")
}

// Match is what an entry picks: the device, or why none.
type Match struct {
	Spec   Spec
	Device *Device // nil: none picked
	// Count is how many plugged-in devices match: 0 absent, 1 picked,
	// more ambiguous (none picked).
	Count int
	// NoAccess: the one device that matches is not this user's to open
	// (Usable); the caller dropped it (Device nil).
	NoAccess bool
}

// Why says why m picked no device; "" when it did.
func (m Match) Why() string {
	switch {
	case m.NoAccess:
		return noAccessWhy
	case m.Count == 0:
		return "not plugged in"
	case m.Device == nil:
		return fmt.Sprintf("%d of them plugged in: add the serial to pick one", m.Count)
	}
	return ""
}

// Pick matches each entry against devs: an entry picks a device only
// when exactly one matches. A device two entries name goes to the first.
func Pick(specs []Spec, devs []Device) []Match {
	ms := make([]Match, 0, len(specs))
	taken := map[string]bool{}
	for _, s := range specs {
		m := Match{Spec: s}
		var hit *Device
		for i := range devs {
			if s.Matches(devs[i]) {
				m.Count++
				hit = &devs[i]
			}
		}
		if m.Count == 1 && !taken[hit.Port] {
			d := *hit
			m.Device = &d
			taken[hit.Port] = true
		}
		ms = append(ms, m)
	}
	return ms
}

// SysRoot is where Scan looks: /sys/bus/usb/devices.
const SysRoot = "/sys/bus/usb/devices"

// ErrNoUSB: the host shows no USB devices (no sysfs bus: not Linux, or
// no USB at all).
var ErrNoUSB = errors.New("no USB devices on this host")

// Scan lists the devices below root (SysRoot): not the hubs (root hubs
// included), sorted by bus and port.
func Scan(root string) ([]Device, error) {
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoUSB
	}
	if err != nil {
		return nil, err
	}
	var devs []Device
	for _, e := range ents {
		name := e.Name()
		// Devices are "1-2.3" (or "usb1", a root hub); "1-2.3:1.0" is
		// an interface.
		if strings.Contains(name, ":") || strings.HasPrefix(name, "usb") {
			continue
		}
		dir := filepath.Join(root, name)
		attr := func(a string) string {
			b, _ := os.ReadFile(filepath.Join(dir, a))
			return strings.TrimSpace(string(b))
		}
		if attr("bDeviceClass") == "09" {
			continue // a hub
		}
		d := Device{Port: name, Maker: clean(attr("manufacturer")), Name: clean(attr("product"))}
		var e1, e2, e3, e4 error
		d.Bus, e1 = strconv.Atoi(attr("busnum"))
		d.Addr, e2 = strconv.Atoi(attr("devnum"))
		v, e3 := strconv.ParseUint(attr("idVendor"), 16, 16)
		p, e4 := strconv.ParseUint(attr("idProduct"), 16, 16)
		if errors.Join(e1, e2, e3, e4) != nil || d.Bus < 1 || d.Bus > 999 || d.Addr < 1 || d.Addr > 999 {
			continue
		}
		d.Vendor, d.Product = uint16(v), uint16(p)
		if s := attr("serial"); validSerial(s) {
			d.Serial = s
		}
		d.Class = class(root, name, attr("bDeviceClass"))
		devs = append(devs, d)
	}
	slices.SortFunc(devs, func(a, b Device) int {
		return cmp.Or(cmp.Compare(a.Bus, b.Bus), cmp.Compare(a.Port, b.Port))
	})
	return devs, nil
}

// clean is a sysfs string as one line of printable text, at most 64
// characters: the device says what it is called.
func clean(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c < ' ' || c == 0x7f || (c >= 0x80 && c < 0xa0) {
			c = '?'
		}
		b.WriteRune(c)
	}
	r := []rune(strings.TrimSpace(b.String()))
	if len(r) > 64 {
		r = r[:64]
	}
	return string(r)
}

// classNames are USB class codes as people say them.
var classNames = map[string]string{
	"01": "audio", "02": "serial", "03": "hid", "06": "camera", "07": "printer",
	"08": "storage", "0a": "serial", "0b": "smartcard", "0e": "video", "e0": "wireless",
	"fe": "dfu", "ff": "vendor",
}

// class is what device name is, by its class or else its interfaces'.
func class(root, name, devClass string) string {
	if c, ok := classNames[strings.ToLower(devClass)]; ok && devClass != "ff" {
		return c
	}
	ifs, _ := filepath.Glob(filepath.Join(root, name+":*", "bInterfaceClass"))
	var cs []string
	for _, f := range ifs {
		b, _ := os.ReadFile(f)
		if c, ok := classNames[strings.ToLower(strings.TrimSpace(string(b)))]; ok && !slices.Contains(cs, c) {
			cs = append(cs, c)
		}
	}
	return strings.Join(cs, "+")
}

// RuleFile is the udev rules file UdevRule's lines go to. Before
// 73-seat-late.rules, which turns uaccess into an ACL.
const RuleFile = "/etc/udev/rules.d/70-vmchamp-usb.rules"

// UdevRule is the rule that lets user (the host's) use d: its owner, and an
// ACL for whoever sits at the seat (uaccess). By the user, not a group:
// rootless Podman maps no host group into the machine.
func UdevRule(d Device, user string) string {
	r := fmt.Sprintf(`SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="%04x", ATTR{idProduct}=="%04x"`, d.Vendor, d.Product)
	if d.Serial != "" {
		r += fmt.Sprintf(`, ATTR{serial}=="%s"`, d.Serial)
	}
	if !plainName(user) {
		return r + `, TAG+="uaccess"`
	}
	return r + fmt.Sprintf(`, OWNER="%s", MODE="0600", TAG+="uaccess"`, user)
}

// plainName tells whether a user name goes into a rule as it is.
func plainName(s string) bool {
	return s != "" && len(s) <= 32 && !strings.ContainsFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.')
	})
}

const ruleApply = "sudo udevadm control --reload && sudo udevadm trigger --action=add --subsystem-match=usb"

// RuleRemoveHelp is how the user removes RuleFile by hand.
const RuleRemoveHelp = "sudo rm " + RuleFile + " && " + ruleApply

// RuleHelp is how the user writes RuleFile with content by hand ("":
// removes it) and has it apply to the plugged-in devices.
func RuleHelp(content string) string {
	if content == "" {
		return RuleRemoveHelp
	}
	return "sudo install -m 0644 /dev/stdin " + RuleFile + " <<'EOF'\n" + strings.TrimRight(content, "\n") + "\nEOF\n" + ruleApply
}
