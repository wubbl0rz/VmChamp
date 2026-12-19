//go:build darwin && cgo && usbd

package libusb

/*
#cgo LDFLAGS: -lusb-1.0 -framework IOKit -framework CoreFoundation -framework Security
#include "libusb_darwin.h"
*/
import "C"

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime/cgo"
	"sync"
	"unsafe"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

var (
	initOnce sync.Once
	lctx     *C.libusb_context
	initErr  error
)

// libusbErr is a libusb call's failure.
func libusbErr(what string, r C.int) error {
	return fmt.Errorf("libusb: %s: %s", what, C.GoString(C.libusb_error_name(r)))
}

// start is libusb's context, made once, and its event thread.
func start() (*C.libusb_context, error) {
	initOnce.Do(func() {
		var c *C.libusb_context
		if r := C.libusb_init(&c); r < 0 {
			initErr = libusbErr("init", r)
			return
		}
		lctx = c
		go func() {
			for {
				C.libusb_handle_events(c)
			}
		}()
	})
	return lctx, initErr
}

// list is what libusb sees, one line per device (bus, address, ids,
// location): for tests and debugging.
func list() ([]string, error) {
	ctx, err := start()
	if err != nil {
		return nil, err
	}
	var l **C.libusb_device
	n := C.libusb_get_device_list(ctx, &l)
	if n < 0 {
		return nil, libusbErr("list devices", C.int(n))
	}
	defer C.libusb_free_device_list(l, 1)
	var out []string
	for _, x := range unsafe.Slice(l, int(n)) {
		var desc C.struct_libusb_device_descriptor
		C.libusb_get_device_descriptor(x, &desc)
		var ports [8]C.uint8_t
		np := max(C.libusb_get_port_numbers(x, &ports[0], C.int(len(ports))), 0)
		ps := make([]uint8, np)
		for i := range ps {
			ps[i] = uint8(ports[i])
		}
		bus := uint8(C.libusb_get_bus_number(x))
		out = append(out, fmt.Sprintf("%d-%d %04x:%04x at %s", bus, uint8(C.libusb_get_device_address(x)),
			uint16(desc.idVendor), uint16(desc.idProduct), usbd.LocationString(locationOf(bus, ps))))
	}
	return out, nil
}

// captures are the captures by id, for the hotplug callback (a stale id is
// one that is closed: nothing happens).
var (
	capMu    sync.Mutex
	captures = map[uintptr]*captured{}
	capNext  uintptr
)

//export goUSBLeft
func goUSBLeft(id C.uintptr_t, dev *C.libusb_device) {
	capMu.Lock()
	c := captures[uintptr(id)]
	capMu.Unlock()
	if c != nil && c.dev == dev {
		c.markGone()
	}
}

// pending is a transfer in flight; goUSBDone says it is done.
type pending struct{ done chan struct{} }

//export goUSBDone
func goUSBDone(h C.uintptr_t) {
	cgo.Handle(h).Value().(*pending).done <- struct{}{}
}

type captured struct {
	id   uintptr
	h    *C.libusb_device_handle
	dev  *C.libusb_device
	info usbip.DeviceInfo
	hp   C.libusb_hotplug_callback_handle
	hpOK bool

	gone     chan struct{}
	goneOnce sync.Once
	close    sync.Once

	mu       sync.Mutex
	cond     *sync.Cond
	closed   bool
	busy     int                                // synchronous calls running
	inflight map[*C.struct_libusb_transfer]bool // submitted, not yet taken back
	claimed  []int                              // interface numbers
	alt      map[int]int                        // alternate setting by interface
	eps      map[uint8]int                      // transfer type by endpoint address
}

// Capture takes d from macOS: it must still be at d.Location with d's
// address, vendor and product.
func Capture(d usbd.Dev) (usbd.Captured, error) {
	ctx, err := start()
	if err != nil {
		return nil, err
	}
	var list **C.libusb_device
	n := C.libusb_get_device_list(ctx, &list)
	if n < 0 {
		return nil, libusbErr("list devices", C.int(n))
	}
	defer C.libusb_free_device_list(list, 1)
	var dev *C.libusb_device
	for _, x := range unsafe.Slice(list, int(n)) {
		if uint32(C.libusb_get_bus_number(x)) != d.Location>>24 || uint8(C.libusb_get_device_address(x)) != d.Address {
			continue
		}
		var ports [8]C.uint8_t
		np := C.libusb_get_port_numbers(x, &ports[0], C.int(len(ports)))
		if np < 0 {
			continue
		}
		ps := make([]uint8, np)
		for i := range ps {
			ps[i] = uint8(ports[i])
		}
		if locationOf(uint8(C.libusb_get_bus_number(x)), ps) != d.Location {
			continue
		}
		var desc C.struct_libusb_device_descriptor
		if r := C.libusb_get_device_descriptor(x, &desc); r < 0 {
			return nil, libusbErr("device descriptor", r)
		}
		if uint16(desc.idVendor) != d.Vendor || uint16(desc.idProduct) != d.Product {
			return nil, fmt.Errorf("usbd: the device at %s is %04x:%04x, not %04x:%04x",
				usbd.LocationString(d.Location), uint16(desc.idVendor), uint16(desc.idProduct), d.Vendor, d.Product)
		}
		dev = x
		break
	}
	if dev == nil {
		return nil, fmt.Errorf("usbd: libusb has no USB device at %s", usbd.LocationString(d.Location))
	}
	var h *C.libusb_device_handle
	if r := C.libusb_open(dev, &h); r < 0 {
		return nil, libusbErr("open", r)
	}
	// darwin: the whole device is captured (once), whatever the interface.
	if r := C.libusb_detach_kernel_driver(h, 0); r < 0 && r != C.LIBUSB_ERROR_NOT_FOUND {
		C.libusb_close(h)
		return nil, libusbErr("capture (detach kernel driver)", r)
	}
	c := &captured{
		h: h, dev: C.libusb_get_device(h), gone: make(chan struct{}),
		inflight: map[*C.struct_libusb_transfer]bool{}, alt: map[int]int{}, eps: map[uint8]int{},
	}
	c.cond = sync.NewCond(&c.mu)
	c.info = c.readInfo(d)
	c.claimAll()

	capMu.Lock()
	capNext++
	c.id = capNext
	captures[c.id] = c
	capMu.Unlock()
	if C.libusb_has_capability(C.LIBUSB_CAP_HAS_HOTPLUG) != 0 {
		c.hpOK = C.vuHotplug(ctx, C.int(d.Vendor), C.int(d.Product), C.uintptr_t(c.id), &c.hp) == C.LIBUSB_SUCCESS
	}
	return c, nil
}

func (c *captured) readInfo(d usbd.Dev) usbip.DeviceInfo {
	var desc C.struct_libusb_device_descriptor
	C.libusb_get_device_descriptor(c.dev, &desc)
	addr := uint8(C.libusb_get_device_address(c.dev))
	bus, dn := deviceIDs(d.Location, addr)
	speed := speedOf(int(C.libusb_get_device_speed(c.dev)))
	if speed == 0 {
		speed = d.Speed
	}
	info := usbip.DeviceInfo{
		BusNum: bus, DevNum: dn, Speed: speed,
		Vendor: uint16(desc.idVendor), Product: uint16(desc.idProduct), BCDDevice: uint16(desc.bcdDevice),
		Class: uint8(desc.bDeviceClass), SubClass: uint8(desc.bDeviceSubClass), Protocol: uint8(desc.bDeviceProtocol),
		NumConfigs: uint8(desc.bNumConfigurations),
	}
	var cfg C.int
	if C.libusb_get_configuration(c.h, &cfg) == 0 && cfg > 0 {
		info.ConfigValue = uint8(cfg)
	}
	var cd *C.struct_libusb_config_descriptor
	if C.libusb_get_active_config_descriptor(c.dev, &cd) == 0 {
		info.NumInterfaces = uint8(cd.bNumInterfaces)
		C.libusb_free_config_descriptor(cd)
	}
	return info
}

// claimAll claims the interfaces of the configuration the device is in and
// learns their endpoints. Interfaces that cannot be claimed are left out.
func (c *captured) claimAll() {
	c.claimed = nil
	c.alt = map[int]int{}
	var cd *C.struct_libusb_config_descriptor
	if C.libusb_get_active_config_descriptor(c.dev, &cd) != 0 {
		c.setEPs(nil)
		return
	}
	defer C.libusb_free_config_descriptor(cd)
	for _, in := range unsafe.Slice(cd._interface, int(cd.bNumInterfaces)) {
		if in.num_altsetting < 1 {
			continue
		}
		num := int(in.altsetting.bInterfaceNumber)
		if C.libusb_claim_interface(c.h, C.int(num)) == 0 {
			c.claimed = append(c.claimed, num)
		}
	}
	c.setEPs(cd)
}

// setEPs learns the endpoints of each interface's current alternate setting.
func (c *captured) setEPs(cd *C.struct_libusb_config_descriptor) {
	eps := map[uint8]int{}
	if cd != nil {
		for _, in := range unsafe.Slice(cd._interface, int(cd.bNumInterfaces)) {
			for _, as := range unsafe.Slice(in.altsetting, int(in.num_altsetting)) {
				if int(as.bAlternateSetting) != c.alt[int(as.bInterfaceNumber)] {
					continue
				}
				for _, ep := range unsafe.Slice(as.endpoint, int(as.bNumEndpoints)) {
					eps[uint8(ep.bEndpointAddress)] = int(ep.bmAttributes & 3)
				}
			}
		}
	}
	c.mu.Lock()
	c.eps = eps
	c.mu.Unlock()
}

func (c *captured) refreshEPs() {
	var cd *C.struct_libusb_config_descriptor
	if C.libusb_get_active_config_descriptor(c.dev, &cd) != 0 {
		c.setEPs(nil)
		return
	}
	c.setEPs(cd)
	C.libusb_free_config_descriptor(cd)
}

func (c *captured) releaseAll() {
	for _, i := range c.claimed {
		C.libusb_release_interface(c.h, C.int(i))
	}
	c.claimed = nil
}

func (c *captured) Info() usbip.DeviceInfo { return c.info }

func (c *captured) Gone() <-chan struct{} { return c.gone }

func (c *captured) markGone() { c.goneOnce.Do(func() { close(c.gone) }) }

// enter starts a synchronous call: false once closed.
func (c *captured) enter() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.busy++
	return true
}

func (c *captured) leave() {
	c.mu.Lock()
	c.busy--
	c.cond.Broadcast()
	c.mu.Unlock()
}

// sync runs a synchronous libusb call as a URB.
func (c *captured) sync(f func() C.int) error {
	if !c.enter() {
		return usbip.ErrNoDevice
	}
	r := f()
	c.leave()
	err := errorStatus(int(r))
	if err == usbip.ErrNoDevice {
		c.markGone()
	}
	return err
}

func (c *captured) Submit(ctx context.Context, t usbip.Transfer) ([]byte, int, error) {
	if s := t.Setup; s != nil {
		typ, req := s[0], s[1]
		val := binary.LittleEndian.Uint16(s[2:])
		idx := binary.LittleEndian.Uint16(s[4:])
		switch {
		case typ == 0x00 && req == 9: // SET_CONFIGURATION
			return nil, 0, c.sync(func() C.int {
				c.releaseAll()
				v := C.int(val)
				if val == 0 {
					v = -1 // libusb's unconfigured
				}
				r := C.libusb_set_configuration(c.h, v)
				c.claimAll()
				return r
			})
		case typ == 0x01 && req == 11: // SET_INTERFACE
			return nil, 0, c.sync(func() C.int {
				r := C.libusb_set_interface_alt_setting(c.h, C.int(idx), C.int(val))
				if r == 0 {
					c.alt[int(idx)] = int(val)
					c.refreshEPs()
				}
				return r
			})
		case typ == 0x02 && req == 1 && val == 0: // CLEAR_FEATURE(ENDPOINT_HALT)
			return nil, 0, c.sync(func() C.int { return C.libusb_clear_halt(c.h, C.uchar(idx)) })
		}
		return c.async(ctx, t, C.LIBUSB_TRANSFER_TYPE_CONTROL)
	}
	c.mu.Lock()
	typ, ok := c.eps[t.EP]
	c.mu.Unlock()
	switch {
	case !ok:
		return nil, 0, usbip.ErrStall
	case typ == C.LIBUSB_TRANSFER_TYPE_ISOCHRONOUS:
		return nil, 0, errIsochronous
	}
	return c.async(ctx, t, typ)
}

// async runs t as a libusb transfer of type typ; a cancelled ctx cancels it.
func (c *captured) async(ctx context.Context, t usbip.Transfer, typ int) ([]byte, int, error) {
	n := t.InLen
	if !t.In() {
		n = len(t.Out)
	}
	off := 0
	if typ == C.LIBUSB_TRANSFER_TYPE_CONTROL {
		if err := controlLen(n); err != nil {
			return nil, 0, err
		}
		off = 8
	}
	size := off + n
	buf := (*C.uchar)(C.malloc(C.size_t(max(size, 1))))
	b := unsafe.Slice((*byte)(unsafe.Pointer(buf)), max(size, 1))
	if off > 0 {
		copy(b, t.Setup[:])
		binary.LittleEndian.PutUint16(b[6:], uint16(n))
	}
	if !t.In() {
		copy(b[off:], t.Out)
	}
	p := &pending{done: make(chan struct{}, 1)}
	h := cgo.NewHandle(p)
	tr := C.vuTransfer(c.h, C.uint8_t(t.EP), C.uint8_t(typ), buf, C.int(size), C.uintptr_t(h))
	if tr == nil {
		C.free(unsafe.Pointer(buf))
		h.Delete()
		return nil, 0, usbip.Status(errnoEPROTO)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		C.libusb_free_transfer(tr)
		h.Delete()
		return nil, 0, usbip.ErrNoDevice
	}
	c.inflight[tr] = true
	c.mu.Unlock()

	if r := C.libusb_submit_transfer(tr); r < 0 {
		c.done(tr)
		C.libusb_free_transfer(tr)
		h.Delete()
		err := errorStatus(int(r))
		if err == usbip.ErrNoDevice {
			c.markGone()
		}
		return nil, 0, err
	}
	stop := context.AfterFunc(ctx, func() { c.cancel(tr) })
	<-p.done
	stop()
	c.done(tr)

	status, got := int(tr.status), int(tr.actual_length)
	got = min(max(got, 0), n)
	var in []byte
	if t.In() {
		in = append([]byte(nil), b[off:off+got]...)
	}
	C.libusb_free_transfer(tr) // and buf
	h.Delete()

	if status == transferCancelled && ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	err := transferStatus(status, closed, t.In(), t.InLen, got, t.Flags)
	if err == usbip.ErrNoDevice {
		c.markGone()
	}
	if t.In() {
		return in, len(in), err
	}
	return nil, got, err
}

// cancel cancels tr if it is still in flight.
func (c *captured) cancel(tr *C.struct_libusb_transfer) {
	c.mu.Lock()
	if c.inflight[tr] {
		C.libusb_cancel_transfer(tr)
	}
	c.mu.Unlock()
}

// done takes tr back: no cancel touches it any more.
func (c *captured) done(tr *C.struct_libusb_transfer) {
	c.mu.Lock()
	delete(c.inflight, tr)
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Close cancels what is in flight, waits for it, and gives the device back
// to macOS (libusb_attach_kernel_driver: it re-enumerates).
func (c *captured) Close() error {
	c.close.Do(func() {
		c.mu.Lock()
		c.closed = true
		for tr := range c.inflight {
			C.libusb_cancel_transfer(tr)
		}
		for len(c.inflight) > 0 || c.busy > 0 {
			c.cond.Wait()
		}
		c.mu.Unlock()

		if c.hpOK {
			C.libusb_hotplug_deregister_callback(lctx, c.hp)
		}
		capMu.Lock()
		delete(captures, c.id)
		capMu.Unlock()
		c.releaseAll()
		C.libusb_attach_kernel_driver(c.h, 0)
		C.libusb_close(c.h)
		c.markGone()
	})
	return nil
}
