//go:build darwin && cgo && !usbd

package iokit

import (
	"errors"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
)

// capture needs libusb, which only the helper's build links in (tag usbd,
// tools/vmassets-darwin/build.sh).
var capture = func(usbd.Dev) (usbd.Captured, error) {
	return nil, errors.New("built without libusb (tag usbd)")
}
