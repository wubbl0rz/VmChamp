package usbd

import (
	"errors"
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// Virtual is a Backend in software: the tests' Mac, with a serial port
// (usbip.ACM) at VirtualLocation and a keyboard (never captured) at
// VirtualKeyboard. Plug and Unplug change what it has.
type Virtual struct {
	mu      sync.Mutex
	devs    map[uint32]Dev
	gone    map[uint32]chan struct{}
	watches map[int]func(Dev)
	n       int
	// Captures counts Capture calls.
	Captures int
}

// The virtual devices' locations.
const (
	VirtualLocation = 0xfe100000
	VirtualKeyboard = 0xfe200000
)

// NewVirtual has the serial port and the keyboard plugged in.
func NewVirtual() *Virtual {
	v := &Virtual{devs: map[uint32]Dev{}, gone: map[uint32]chan struct{}{}, watches: map[int]func(Dev){}}
	v.devs[VirtualLocation] = Dev{Location: VirtualLocation, Address: 1, Vendor: usbip.ACMVendor, Product: usbip.ACMProduct, Serial: "VMCHAMP0001", Speed: usbip.SpeedFull}
	v.devs[VirtualKeyboard] = Dev{Location: VirtualKeyboard, Address: 2, Vendor: 0x05ac, Product: 0x024f, Speed: usbip.SpeedFull, Input: true}
	return v
}

func (v *Virtual) Devices() ([]Dev, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []Dev
	for _, d := range v.devs {
		out = append(out, d)
	}
	return out, nil
}

func (v *Virtual) Capture(loc uint32) (Captured, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.Captures++
	d, ok := v.devs[loc]
	if !ok || loc != VirtualLocation {
		return nil, errors.New("no such device")
	}
	g := make(chan struct{})
	v.gone[loc] = g
	a := usbip.NewACM()
	a.BusNum, a.DevNum = loc>>24, uint32(d.Address)
	return &virtualCaptured{ACM: a, gone: g}, nil
}

func (v *Virtual) Watch(f func(Dev)) (func(), error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.n++
	id := v.n
	v.watches[id] = f
	return func() { v.mu.Lock(); delete(v.watches, id); v.mu.Unlock() }, nil
}

// Unplug takes the serial port away; Plug brings it back (an arrival).
func (v *Virtual) Unplug() {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.devs, VirtualLocation)
	if g := v.gone[VirtualLocation]; g != nil {
		close(g)
		delete(v.gone, VirtualLocation)
	}
}

func (v *Virtual) Plug() {
	d := Dev{Location: VirtualLocation, Address: 3, Vendor: usbip.ACMVendor, Product: usbip.ACMProduct, Serial: "VMCHAMP0001", Speed: usbip.SpeedFull}
	v.mu.Lock()
	v.devs[VirtualLocation] = d
	var fs []func(Dev)
	for _, f := range v.watches {
		fs = append(fs, f)
	}
	v.mu.Unlock()
	for _, f := range fs {
		f(d)
	}
}

type virtualCaptured struct {
	*usbip.ACM
	gone chan struct{}
	once sync.Once
}

func (c *virtualCaptured) Gone() <-chan struct{} { return c.gone }
func (c *virtualCaptured) Close() error          { return nil }
