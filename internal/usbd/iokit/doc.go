// Package iokit is the usbd.Backend of a Mac: its USB devices as IOKit
// shows them (the IO registry's IOUSBHostDevice services), read only.
// Devices, Watch and the hub and input checks read the registry; the
// capture and the transfers are package libusb's (capture_darwin.go, a
// func var, so another capture can take its place).
//
// It is untested on a real device (the rented Mac has none): what ran there
// is the listing of the Mac's own hubs, Watch's start and stop, and a capture
// of a location where no device is.
package iokit
