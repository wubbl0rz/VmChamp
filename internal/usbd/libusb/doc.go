// Package libusb is the capture of a Mac's USB device for package usbd: the
// device taken from macOS with libusb (libusb_detach_kernel_driver, which
// libusb's darwin backend does as IOKit's device capture, root only) and its
// transfers run with libusb's asynchronous API, served as a usbip.Device.
//
// It links libusb-1.0 as a dylib (LGPL): the build points CGO_CFLAGS at its
// include/libusb-1.0 and CGO_LDFLAGS at its lib.
//
// It is untested on a real device (the rented Mac has none): what ran there is
// libusb's start, its device list, and a capture of a location where no
// device is. The status mapping (status.go) is plain Go, tested on any OS.
//
// The cgo part needs the build tag usbd and libusb's headers and static
// library: tools/vmassets-darwin/build.sh builds it and runs its tests.
package libusb
