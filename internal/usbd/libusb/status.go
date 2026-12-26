package libusb

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// libusb_transfer_status.
const (
	transferCompleted = 0
	transferError     = 1
	transferTimedOut  = 2
	transferCancelled = 3
	transferStall     = 4
	transferNoDevice  = 5
	transferOverflow  = 6
)

// libusb_error.
const (
	errIO           = -1
	errInvalidParam = -2
	errAccess       = -3
	errNoDevice     = -4
	errNotFound     = -5
	errBusy         = -6
	errTimeout      = -7
	errOverflow     = -8
	errPipe         = -9
	errInterrupted  = -10
	errNoMem        = -11
	errNotSupported = -12
)

// Errno values a URB may end with that package usbip has no name for.
const (
	errnoEXDEV      = -18
	errnoEINVAL     = -22
	errnoEPROTO     = -71
	errnoEOVERFLOW  = -75
	errnoECONNRESET = -104
	errnoETIMEDOUT  = -110
	errnoEREMOTEIO  = -121
)

// URB_SHORT_NOT_OK of the kernel's transfer flags.
const urbShortNotOK = 0x1

// errIsochronous: isochronous endpoints are not served.
const errIsochronous = usbip.Status(errnoEXDEV)

// controlLen refuses a control transfer of n bytes that its setup's
// 16-bit wLength cannot say.
func controlLen(n int) error {
	if n < 0 || n > 0xffff {
		return usbip.Status(errnoEINVAL)
	}
	return nil
}

// transferStatus is a finished transfer's URB status. closed: the capture
// was closed (what it cancelled is gone for the guest). An IN that read got
// of want bytes fails a URB that may not be short.
func transferStatus(status int, closed, in bool, want, got int, flags uint32) error {
	switch status {
	case transferCompleted:
		if in && got < want && flags&urbShortNotOK != 0 {
			return usbip.Status(errnoEREMOTEIO)
		}
		return nil
	case transferStall:
		return usbip.ErrStall
	case transferNoDevice:
		return usbip.ErrNoDevice
	case transferCancelled:
		if closed {
			return usbip.ErrNoDevice
		}
		return usbip.Status(errnoECONNRESET)
	case transferOverflow:
		return usbip.Status(errnoEOVERFLOW)
	case transferTimedOut:
		return usbip.Status(errnoETIMEDOUT)
	}
	return usbip.Status(errnoEPROTO)
}

// errorStatus is a libusb call's result as a URB status, nil for success.
func errorStatus(r int) error {
	switch {
	case r >= 0:
		return nil
	case r == errNoDevice:
		return usbip.ErrNoDevice
	case r == errPipe || r == errNotFound:
		return usbip.ErrStall
	case r == errTimeout:
		return usbip.Status(errnoETIMEDOUT)
	case r == errOverflow:
		return usbip.Status(errnoEOVERFLOW)
	}
	return usbip.Status(errnoEPROTO)
}

// usbDev is a device as libusb lists it. Location comes from its port
// numbers, which depend on what macOS calls the ports' properties (it
// changed with macOS 26).
type usbDev struct {
	Bus, Address    uint8
	Location        uint32
	Vendor, Product uint16
}

func (u usbDev) String() string {
	return fmt.Sprintf("%d-%d %04x:%04x at %s", u.Bus, u.Address, u.Vendor, u.Product, usbd.LocationString(u.Location))
}

// is tells whether u is IOKit's device d: the same ids and bus, and the
// address, which is one device's on its bus; without one, the location.
func (u usbDev) is(d usbd.Dev) bool {
	if u.Vendor != d.Vendor || u.Product != d.Product || uint32(u.Bus) != d.Location>>24 {
		return false
	}
	if d.Address != 0 {
		return u.Address == d.Address
	}
	return u.Location == d.Location
}

// notSeen is the error of a device d that is not among what libusb lists.
func notSeen(d usbd.Dev, seen []usbDev) error {
	var l []string
	for _, u := range seen {
		l = append(l, u.String())
	}
	return fmt.Errorf("libusb has no %04x:%04x at %s with address %d, only: %s", d.Vendor, d.Product,
		usbd.LocationString(d.Location), d.Address, cmp.Or(strings.Join(l, ", "), "none"))
}

// locationOf is IOKit's locationID of a device from libusb's bus number
// (darwin: locationID>>24) and port numbers (a nibble each, from the top).
func locationOf(bus uint8, ports []uint8) uint32 {
	l := uint32(bus) << 24
	for i, p := range ports {
		if i >= 6 {
			break
		}
		l |= uint32(p&0xf) << (20 - 4*i)
	}
	return l
}

// speedOf is libusb_speed as usbip's; 0 unknown.
func speedOf(s int) uint32 {
	switch s {
	case 1:
		return usbip.SpeedLow
	case 2:
		return usbip.SpeedFull
	case 3:
		return usbip.SpeedHigh
	case 4, 5, 6:
		return usbip.SpeedSuper
	}
	return 0
}

// deviceIDs are the bus and device number usbip reports for a device.
func deviceIDs(location uint32, address uint8) (bus, dev uint32) {
	bus, dev = location>>24, uint32(address)
	if bus == 0 {
		bus = 1
	}
	if dev == 0 {
		dev = 1
	}
	return bus, dev
}
