//go:build !linux

package usbip

import (
	"errors"
	"io"
	"time"
)

// GuestAccept: guests are Linux.
func GuestAccept(io.Writer, time.Duration) error {
	return errors.New("usbip: the guest's end is Linux only")
}
