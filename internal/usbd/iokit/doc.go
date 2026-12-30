// Package iokit is the usbd.Backend of a Mac: its USB devices as the IO
// registry shows them (IOUSBHostDevice), read only. The capture and the
// transfers are package libusb's (capture_darwin.go, a func var, so another
// capture can take its place).
//
// It is untested on a real device: what ran on a Mac is the listing of its
// own hubs, Watch's start and stop, and a capture of a location where no
// device is.
package iokit
