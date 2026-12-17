// Package usbd is vmchamp's USB helper on a Mac: a small root daemon
// (vmchamp-usbd, started by launchd) that takes USB devices from macOS
// (IOKit's device capture, which root may do without an entitlement) and
// serves each over USB/IP on a connection vmchamp hands it: the vsock
// connection into a vm machine, whose guest imports it into vhci-hcd.
//
// vmchamp talks to it on a unix socket: one JSON request per line, one JSON
// reply per line; an attach comes with the connection's fd (SCM_RIGHTS).
// Only the user it was installed for may talk to it (the peer's uid). Its
// devices go back to macOS when that connection ends: a vmchamp bridge that
// ends (the machine stopped, or it crashed) leaves no device captured.
//
// The capture itself is the Backend, IOKit in cmd/vmchamp-krun (cgo); all
// else here is plain Go, tested on any OS with a Backend in software.
package usbd

import (
	"fmt"
	"strconv"

	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// Socket is where the daemon listens (launchd makes it).
const Socket = "/var/run/vmchamp-usbd.sock"

// Label is the daemon's launchd label; its plist and binary are the two
// system files of vmchamp on a Mac.
const (
	Label     = "vmchamp.usbd"
	PlistFile = "/Library/LaunchDaemons/" + Label + ".plist"
	BinFile   = "/Library/PrivilegedHelperTools/vmchamp-usbd"
)

// Ops of a request.
const (
	OpHello  = "hello"  // the daemon's version
	OpClaim  = "claim"  // capture these devices as soon as they show up
	OpAttach = "attach" // capture one and serve it on the fd that comes along
	OpDetach = "detach" // give one back
	OpList   = "list"   // what this connection has attached
)

// Request is one line vmchamp sends.
type Request struct {
	Op string
	// Specs: OpClaim's devices (usb.Spec strings).
	Specs []string `json:",omitempty"`
	// Location and Spec: OpAttach's device, by where it is plugged in and
	// what it must be (vendor:product[:serial]): a different device at
	// that place is refused.
	Location uint32 `json:",omitempty"`
	Spec     string `json:",omitempty"`
	// ID: OpDetach's attachment.
	ID int `json:",omitempty"`
}

// Reply is the daemon's answer.
type Reply struct {
	Err      string     `json:",omitempty"`
	Version  string     `json:",omitempty"`
	ID       int        `json:",omitempty"`
	Attached []Attached `json:",omitempty"`
}

// Attached is a device this connection has in a machine.
type Attached struct {
	ID       int
	Location uint32
	Spec     string
}

// Dev is a USB device of the Mac, as the Backend sees it.
type Dev struct {
	Location        uint32 // IOKit's locationID: where it is plugged in
	Address         uint8
	Vendor, Product uint16
	Serial          string
	Speed           uint32 // usbip.SpeedLow …
	// Hub: a hub, never captured.
	Hub bool
	// Input: a keyboard or pointing device (a HID interface with the boot
	// keyboard or mouse protocol, or a HID usage of the generic desktop page
	// for a pointer, mouse, keyboard or keypad): never captured, the Mac's
	// own keyboard and mouse stay the Mac's.
	Input bool
}

// Spec is d as an entry of the setting devices names it.
func (d Dev) Spec() usb.Spec { return usb.Spec{Vendor: d.Vendor, Product: d.Product, Serial: d.Serial} }

// Refusal says why d is never captured, "" if it may be.
func (d Dev) Refusal() string {
	switch {
	case d.Hub:
		return "a hub"
	case d.Input:
		return "a keyboard or pointing device: the Mac keeps those"
	}
	return ""
}

// Captured is a device taken from macOS: a usbip.Device until Close gives it
// back. Gone is closed when it is unplugged (or re-enumerates).
type Captured interface {
	usbip.Device
	Gone() <-chan struct{}
	Close() error
}

// Backend is the Mac's USB devices.
type Backend interface {
	Devices() ([]Dev, error)
	// Capture takes the device at location from macOS: its drivers end.
	Capture(location uint32) (Captured, error)
	// Watch calls arrived for each device that shows up from now on, until
	// stop is called.
	Watch(arrived func(Dev)) (stop func(), err error)
}

func parseSpecs(ss []string) ([]usb.Spec, error) {
	var out []usb.Spec
	for _, s := range ss {
		sp, err := usb.ParseSpec(s)
		if err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, nil
}

// LocationString is a location as the Mac's tools show it.
func LocationString(l uint32) string { return fmt.Sprintf("%08x", l) }

// ParseLocation reads LocationString's.
func ParseLocation(s string) (uint32, error) {
	if len(s) != 8 {
		return 0, fmt.Errorf("location %q", s)
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, fmt.Errorf("location %q", s)
	}
	return uint32(n), nil
}
