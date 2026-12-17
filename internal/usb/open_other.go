//go:build !linux && !darwin

package usb

import (
	"errors"
	"os"
)

// Usable: only Linux passes USB devices.
func Usable(Device) bool { return false }

// Open: only Linux passes USB devices.
func Open(Device) (*os.File, error) { return nil, errors.New("USB devices: Linux only") }

// Host: only Linux and macOS pass USB devices.
func Host() ([]Device, error) { return nil, ErrNoUSB }

const noAccessWhy = "this host passes no USB devices"
