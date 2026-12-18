//go:build darwin && cgo

package iokit

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework IOKit -framework Foundation -framework CoreFoundation
#include <stdlib.h>
#include "iokit_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
)

// New is the Mac's USB devices as IOKit shows them.
func New() (usbd.Backend, error) { return backend{}, nil }

type backend struct{}

func devOf(d *C.vcDev) usbd.Dev {
	return usbd.Dev{
		Location: uint32(d.location),
		Address:  uint8(d.address),
		Vendor:   uint16(d.vendor),
		Product:  uint16(d.product),
		Serial:   cleanSerial(C.GoString(&d.serial[0])),
		Speed:    speedOf(int(d.deviceSpeed), int(d.usbSpeed)),
		Hub:      d.hub != 0,
		Input:    d.input != 0,
	}
}

func (backend) Devices() ([]usbd.Dev, error) {
	var a *C.vcDev
	n := C.vcDevices(&a)
	if n < 0 {
		return nil, errors.New("usbd: IOKit: cannot list the USB devices")
	}
	defer C.free(unsafe.Pointer(a))
	var out []usbd.Dev
	for _, d := range unsafe.Slice(a, int(n)) {
		out = append(out, devOf(&d))
	}
	return out, nil
}

// Capture takes the device at location from macOS with capture (libusb's
// now), after checking it is still the one IOKit shows there.
func (b backend) Capture(location uint32) (usbd.Captured, error) {
	ds, err := b.Devices()
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if d.Location == location {
			return capture(d)
		}
	}
	return nil, fmt.Errorf("usbd: no USB device at %s", usbd.LocationString(location))
}

type watcher struct {
	arrived func(usbd.Dev)
	stopped atomic.Bool
}

//export goVCArrived
func goVCArrived(h C.uintptr_t, s C.io_service_t) {
	w := cgo.Handle(h).Value().(*watcher)
	// Never block IOKit's queue: wait for the device's interfaces (its input
	// check reads them) on a goroutine.
	go func() {
		C.vcWaitQuiet(s, 5000)
		var d C.vcDev
		ok := C.vcFill(s, &d) == 0
		C.IOObjectRelease(s)
		if ok && !w.stopped.Load() {
			w.arrived(devOf(&d))
		}
	}()
}

func (backend) Watch(arrived func(usbd.Dev)) (func(), error) {
	w := &watcher{arrived: arrived}
	h := cgo.NewHandle(w)
	var ret C.int32_t
	p := C.vcWatchStart(C.uintptr_t(h), &ret)
	if p == nil {
		h.Delete()
		return nil, fmt.Errorf("usbd: IOKit: watch USB devices: error %#08x", uint32(ret))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			w.stopped.Store(true)
			C.vcWatchStop(p)
			h.Delete()
		})
	}, nil
}
