//go:build darwin && cgo && usbd

package iokit

import "github.com/wubbl0rz/VmChamp/internal/usbd/libusb"

// capture takes a device from macOS: libusb's capture. A func var, so
// another capture can take its place without touching the rest.
var capture = libusb.Capture
