package libusb

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

func TestTransferStatus(t *testing.T) {
	for _, c := range []struct {
		status    int
		closed    bool
		in        bool
		want, got int
		flags     uint32
		err       error
	}{
		{transferCompleted, false, true, 64, 10, 0, nil},
		{transferCompleted, false, true, 64, 10, urbShortNotOK, usbip.Status(-121)},
		{transferCompleted, false, true, 64, 64, urbShortNotOK, nil},
		{transferCompleted, false, false, 0, 8, urbShortNotOK, nil},
		{transferStall, false, true, 64, 0, 0, usbip.ErrStall},
		{transferNoDevice, false, false, 0, 0, 0, usbip.ErrNoDevice},
		{transferCancelled, true, true, 64, 0, 0, usbip.ErrNoDevice},
		{transferCancelled, false, true, 64, 0, 0, usbip.Status(-104)},
		{transferOverflow, false, true, 64, 64, 0, usbip.Status(-75)},
		{transferTimedOut, false, true, 64, 0, 0, usbip.Status(-110)},
		{transferError, false, true, 64, 0, 0, usbip.Status(-71)},
		{99, false, true, 64, 0, 0, usbip.Status(-71)},
	} {
		if err := transferStatus(c.status, c.closed, c.in, c.want, c.got, c.flags); err != c.err {
			t.Errorf("transferStatus(%d, closed %t, in %t, %d of %d, %#x) = %v, want %v",
				c.status, c.closed, c.in, c.got, c.want, c.flags, err, c.err)
		}
	}
}

func TestErrorStatus(t *testing.T) {
	for r, want := range map[int]error{
		0: nil, 3: nil, errNoDevice: usbip.ErrNoDevice, errPipe: usbip.ErrStall,
		errNotFound: usbip.ErrStall, errTimeout: usbip.Status(-110), errOverflow: usbip.Status(-75),
		errIO: usbip.Status(-71), errBusy: usbip.Status(-71), errNotSupported: usbip.Status(-71),
	} {
		if got := errorStatus(r); got != want {
			t.Errorf("errorStatus(%d) = %v, want %v", r, got, want)
		}
	}
}

func TestLocationOf(t *testing.T) {
	for _, c := range []struct {
		bus   uint8
		ports []uint8
		want  uint32
	}{
		{2, []uint8{1}, 0x02100000},
		{0x22, []uint8{3, 2}, 0x22320000},
		{1, nil, 0x01000000},
		{1, []uint8{1, 2, 3, 4, 5, 6, 7}, 0x01123456},
	} {
		if got := locationOf(c.bus, c.ports); got != c.want {
			t.Errorf("locationOf(%d, %v) = %08x, want %08x", c.bus, c.ports, got, c.want)
		}
	}
}

// The bus address names the device, also when libusb's ports do not give
// IOKit's location; never a device with other ids.
func TestUSBDevIs(t *testing.T) {
	d := usbd.Dev{Location: 0x01211000, Address: 4, Vendor: 0x0781, Product: 0x5581}
	u := usbDev{Bus: 1, Address: 4, Location: 0x01000000, Vendor: 0x0781, Product: 0x5581}
	other, ids, bus := u, u, u
	other.Address, other.Location = 5, d.Location
	ids.Product++
	bus.Bus = 2
	if !u.is(d) || other.is(d) || ids.is(d) || bus.is(d) {
		t.Errorf("%t %t %t %t", u.is(d), other.is(d), ids.is(d), bus.is(d))
	}
	d.Address = 0
	if u.is(d) || !other.is(d) {
		t.Error("without an address: not by the location")
	}
	if err := notSeen(d, []usbDev{u}); !strings.Contains(err.Error(), "1-4 0781:5581 at 01000000") {
		t.Error(err)
	}
}

func TestSpeedOf(t *testing.T) {
	for s, want := range map[int]uint32{0: 0, 1: usbip.SpeedLow, 2: usbip.SpeedFull, 3: usbip.SpeedHigh, 4: usbip.SpeedSuper, 5: usbip.SpeedSuper} {
		if got := speedOf(s); got != want {
			t.Errorf("speedOf(%d) = %d, want %d", s, got, want)
		}
	}
}

func TestDeviceIDs(t *testing.T) {
	if b, d := deviceIDs(0x02100000, 2); b != 2 || d != 2 {
		t.Errorf("deviceIDs = %d-%d", b, d)
	}
	if b, d := deviceIDs(0x00100000, 0); b != 1 || d != 1 {
		t.Errorf("deviceIDs = %d-%d", b, d)
	}
}

// A control transfer longer than wLength can say is refused, not cut
// to its low 16 bits.
func TestControlLen(t *testing.T) {
	for n, ok := range map[int]bool{0: true, 0xffff: true, 0x10000: false, 0x10040: false, -1: false} {
		if err := controlLen(n); (err == nil) != ok || !ok && err != usbip.Status(errnoEINVAL) {
			t.Errorf("%d bytes: %v", n, err)
		}
	}
}
