package usb

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// The Mac's USB devices come from ioreg -a -r -c IOUSBHostDevice -l: a plist
// with one dict per device at the top of its tree and its subtree
// (interfaces, HID devices, disks). -r lists no match below another match
// again: the devices behind a hub are only in the hub's subtree. No cgo:
// vmchamp has none on a Mac.

// IORegArgs are ioreg's arguments for ParseIOReg.
var IORegArgs = []string{"-a", "-r", "-c", "IOUSBHostDevice", "-l"}

// ParseIOReg reads ioreg's plist: the devices, as Scan has them on Linux.
// Port is IOKit's locationID ("%08x"), Bus its top byte, Addr the USB
// address. Left out: hubs, and keyboards and pointing devices (a HID
// interface with the boot keyboard or mouse protocol, or a HID usage for a
// pointer, mouse, keyboard or keypad): the Mac keeps those, its helper never
// takes one.
func ParseIOReg(r io.Reader) ([]Device, error) {
	v, err := parsePlist(r)
	if err != nil {
		return nil, err
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, errors.New("ioreg: not an array")
	}
	var devs []Device
	var walk func(nodes []any)
	walk = func(nodes []any) {
		for _, e := range nodes {
			m, ok := e.(map[string]any)
			if !ok {
				continue
			}
			if ioregIsDevice(m) {
				d, ok := ioregDevice(m)
				if ok && !slices.ContainsFunc(devs, func(o Device) bool { return o.Port == d.Port }) {
					devs = append(devs, d)
				}
			}
			kids, _ := m["IORegistryEntryChildren"].([]any)
			walk(kids)
		}
	}
	walk(arr)
	slices.SortFunc(devs, func(a, b Device) int { return strings.Compare(a.Port, b.Port) })
	return devs, nil
}

// ioregIsDevice tells a device (a hub too) from what is below it: its
// interfaces have its ids and location as well.
func ioregIsDevice(m map[string]any) bool {
	if plistStr(m, "IOObjectClass") == "IOUSBHostDevice" {
		return true
	}
	_, id := plistInt(m, "idVendor")
	_, cls := plistInt(m, "bDeviceClass")
	_, ifc := plistInt(m, "bInterfaceClass")
	return id && cls && !ifc
}

func ioregDevice(m map[string]any) (Device, bool) {
	loc, ok1 := plistInt(m, "locationID")
	ven, ok2 := plistInt(m, "idVendor")
	prod, ok3 := plistInt(m, "idProduct")
	if !ok1 || !ok2 || !ok3 || ven < 0 || ven > 0xffff || prod < 0 || prod > 0xffff || loc < 0 || loc > 0xffffffff {
		return Device{}, false
	}
	cls, _ := plistInt(m, "bDeviceClass")
	if cls == 9 {
		return Device{}, false // a hub
	}
	ifs, disks, input := ioregBelow(m)
	if input {
		return Device{}, false
	}
	addr, ok := plistInt(m, "USB Address")
	if !ok {
		addr, _ = plistInt(m, "kUSBAddress")
	}
	d := Device{
		Disks:  disks,
		Port:   fmt.Sprintf("%08x", loc),
		Bus:    max(1, int(loc>>24)),
		Addr:   max(1, int(addr)),
		Vendor: uint16(ven), Product: uint16(prod),
		Maker: clean(plistStr(m, "USB Vendor Name", "kUSBVendorString")),
		Name:  clean(plistStr(m, "USB Product Name", "kUSBProductString")),
	}
	if s := plistStr(m, "USB Serial Number", "kUSBSerialNumberString"); validSerial(s) {
		d.Serial = s
	}
	d.Class = macClass(int(cls), ifs)
	return d, true
}

var diskRE = regexp.MustCompile(`^disk[0-9]+$`)

// ioregBelow walks m's subtree, not into another device: the interface
// classes, the whole disks, and whether it is a keyboard or pointing device.
func ioregBelow(m map[string]any) (ifClasses []int, disks []string, input bool) {
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		kids, _ := n["IORegistryEntryChildren"].([]any)
		for _, k := range kids {
			c, ok := k.(map[string]any)
			if !ok {
				continue
			}
			if ioregIsDevice(c) {
				continue // behind a hub: ParseIOReg's walk has it
			}
			if b := plistStr(c, "BSD Name"); c["Whole"] == true && diskRE.MatchString(b) {
				disks = append(disks, b)
			}
			if ic, ok := plistInt(c, "bInterfaceClass"); ok {
				ifClasses = append(ifClasses, int(ic))
				if p, _ := plistInt(c, "bInterfaceProtocol"); ic == 3 && (p == 1 || p == 2) {
					input = true
				}
			}
			if hidInput(c) {
				input = true
			}
			walk(c)
		}
	}
	walk(m)
	return ifClasses, disks, input
}

// hidInput: a HID usage of the generic desktop page for a pointer, mouse,
// keyboard or keypad.
func hidInput(n map[string]any) bool {
	is := func(page, usage int64) bool { return page == 1 && slices.Contains([]int64{1, 2, 6, 7}, usage) }
	p, ok1 := plistInt(n, "PrimaryUsagePage")
	u, ok2 := plistInt(n, "PrimaryUsage")
	if ok1 && ok2 && is(p, u) {
		return true
	}
	pairs, _ := n["DeviceUsagePairs"].([]any)
	for _, e := range pairs {
		if pm, ok := e.(map[string]any); ok {
			p, _ := plistInt(pm, "DeviceUsagePage")
			u, _ := plistInt(pm, "DeviceUsage")
			if is(p, u) {
				return true
			}
		}
	}
	return false
}

// macClass is Class from the device's class or its interfaces'.
func macClass(dev int, ifs []int) string {
	hex := func(c int) string { return fmt.Sprintf("%02x", c) }
	if c, ok := classNames[hex(dev)]; ok && dev != 0xff {
		return c
	}
	var cs []string
	for _, i := range ifs {
		if c, ok := classNames[hex(i)]; ok && !slices.Contains(cs, c) {
			cs = append(cs, c)
		}
	}
	return strings.Join(cs, "+")
}

// Limit says what of d does not work in a vm on this host, "" for nothing:
// on a Mac the audio and video of a device, whose isochronous transfers
// the USB helper does not serve.
func Limit(d Device) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	return isoLimit(d.Class)
}

func isoLimit(class string) string {
	var w []string
	for _, c := range strings.Split(class, "+") {
		if c == "audio" || c == "video" {
			w = append(w, c)
		}
	}
	switch len(w) {
	case 0:
		return ""
	case 1:
		return w[0] + " does not work in a vm on a Mac"
	}
	return strings.Join(w, " and ") + " do not work in a vm on a Mac"
}

func plistInt(m map[string]any, k string) (int64, bool) {
	v, ok := m[k].(int64)
	return v, ok
}

func plistStr(m map[string]any, ks ...string) string {
	for _, k := range ks {
		if s, ok := m[k].(string); ok {
			return s
		}
	}
	return ""
}

// plistMax bounds what parsePlist reads.
const plistMax = 64 << 20

// parsePlist reads an XML plist: dict (map), array, string, integer (int64),
// true/false, data ([]byte), real and date (as strings).
func parsePlist(r io.Reader) (any, error) {
	dec := xml.NewDecoder(io.LimitReader(r, plistMax))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("ioreg: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local != "plist" {
			return plistValue(dec, se, 0)
		}
	}
}

func plistValue(dec *xml.Decoder, se xml.StartElement, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("ioreg: nested too deep")
	}
	switch se.Name.Local {
	case "dict":
		m := map[string]any{}
		key := ""
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return m, nil
			case xml.StartElement:
				if t.Name.Local == "key" {
					var k string
					if err := dec.DecodeElement(&k, &t); err != nil {
						return nil, err
					}
					key = k
					continue
				}
				v, err := plistValue(dec, t, depth+1)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
		}
	case "array":
		var a []any
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return a, nil
			case xml.StartElement:
				v, err := plistValue(dec, t, depth+1)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
		}
	case "true", "false":
		if err := dec.Skip(); err != nil {
			return nil, err
		}
		return se.Name.Local == "true", nil
	}
	var s string
	if err := dec.DecodeElement(&s, &se); err != nil {
		return nil, err
	}
	switch se.Name.Local {
	case "integer":
		n, err := strconv.ParseInt(strings.TrimSpace(s), 0, 64)
		if err != nil {
			u, uerr := strconv.ParseUint(strings.TrimSpace(s), 0, 64)
			if uerr != nil {
				return nil, fmt.Errorf("ioreg: integer %q", s)
			}
			n = int64(u)
		}
		return n, nil
	case "data":
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
		if err != nil {
			return nil, fmt.Errorf("ioreg: data: %w", err)
		}
		return b, nil
	}
	return s, nil
}
