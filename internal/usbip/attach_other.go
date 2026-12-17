//go:build !linux

package usbip

import "errors"

// LoadVHCI: vhci-hcd is Linux's.
func LoadVHCI() error { return errors.New("vhci-hcd: Linux only") }

// Attach: vhci-hcd is Linux's.
func Attach(int, DeviceInfo) (int, error) { return 0, errors.New("vhci-hcd: Linux only") }
