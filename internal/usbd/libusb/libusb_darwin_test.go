//go:build darwin && cgo && usbd

package libusb

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
)

func TestStart(t *testing.T) {
	if _, err := start(); err != nil {
		t.Fatal(err)
	}
	l, err := list()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l {
		t.Log(s)
	}
}

func TestCaptureMissing(t *testing.T) {
	_, err := Capture(usbd.Dev{Location: 0x7f654321, Address: 99, Vendor: 0x1209, Product: 0x0001})
	if err == nil {
		t.Fatal("captured a device that is not there")
	}
	t.Log(err)
}
