//go:build !linux

package usb

import (
	"errors"
	"os"
)

// Usable: only Linux passes USB devices.
func Usable(Device) bool { return false }

// Open: only Linux passes USB devices.
func Open(Device) (*os.File, error) { return nil, errors.New("USB devices: Linux only") }
