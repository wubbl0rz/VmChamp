//go:build !linux

package engine

import "errors"

// ContainerUSB runs only in a Linux container machine.
func ContainerUSB([]string) error { return errors.New("container-usb: not supported on this OS") }
