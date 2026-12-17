package usb

import (
	"errors"
	"os"
)

// Open: a Mac has no device nodes to hand over; its USB helper takes the
// device (package usbd).
func Open(Device) (*os.File, error) {
	return nil, errors.New("USB devices on a Mac: through the USB helper only")
}
