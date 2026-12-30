// Package usbip is the USB/IP protocol as vmchamp speaks it: a USB device
// of the host in a vm machine on a Mac. The host's end serves one device on
// one connection (Serve); the guest's end imports it into the kernel's
// vhci-hcd (Attach, Linux only). Each connection carries exactly one device,
// so the import request's bus id means nothing here: the server answers with
// its device whatever it asks for.
//
// The wire format is the Linux kernel's (Documentation/usb/usbip_protocol.rst):
// big-endian, a 48-byte header per command. Everything from the other end is
// checked before use: the guest is not trusted (its root sends what it likes),
// and the host's end may run as root.
package usbip

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// VsockPort is the guest's vsock port a device comes in on: usbip's TCP port.
const VsockPort = 3240

// Version is the protocol version both ends send.
const Version = 0x0111

// Operation codes of the import handshake.
const (
	opReqImport = 0x8003
	opRepImport = 0x0003
)

// Commands after the handshake.
const (
	cmdSubmit = 1
	cmdUnlink = 2
	retSubmit = 3
	retUnlink = 4
)

// Directions in a command's header.
const (
	dirOut = 0
	dirIn  = 1
)

// Speeds as the kernel's enum usb_device_speed has them.
const (
	SpeedLow   = 1
	SpeedFull  = 2
	SpeedHigh  = 3
	SpeedSuper = 5
)

// Errno values a reply carries, negative as the kernel's URB status.
const (
	errENOENT     = -2
	errEPIPE      = -32 // a stalled endpoint
	errENOSYS     = -38
	errECONNRESET = -104
	errEXDEV      = -18
	errEOVERFLOW  = -75
	errEPROTO     = -71
	errESHUTDOWN  = -108
)

// Limits on what the other end may ask for.
const (
	// MaxTransfer is the largest transfer of one URB; Linux's usbfs allows
	// 16 MiB in all, a single URB is far smaller in practice.
	MaxTransfer = 16 << 20
	// maxISOPackets bounds an isochronous URB's descriptors (refused anyway).
	maxISOPackets = 1024
)

// headerSize is the size of every command's header.
const headerSize = 48

// busIDSize and pathSize are the sizes of the strings in a device record.
const (
	busIDSize  = 32
	pathSize   = 256
	deviceSize = pathSize + busIDSize + 24
)

// DeviceInfo is what the import reply says about the device.
type DeviceInfo struct {
	BusNum, DevNum  uint32
	Speed           uint32 // SpeedLow …
	Vendor, Product uint16
	BCDDevice       uint16
	Class           uint8
	SubClass        uint8
	Protocol        uint8
	ConfigValue     uint8 // the configuration it is in, 0 none
	NumConfigs      uint8
	NumInterfaces   uint8
}

// DevID is the device's id in commands: bus and device number.
func (d DeviceInfo) DevID() uint32 { return d.BusNum<<16 | d.DevNum&0xffff }

// BusID is the device as usbip names it ("1-2").
func (d DeviceInfo) BusID() string { return fmt.Sprintf("%d-%d", d.BusNum, d.DevNum) }

func (d DeviceInfo) check() error {
	switch {
	case d.Speed != SpeedLow && d.Speed != SpeedFull && d.Speed != SpeedHigh && d.Speed != SpeedSuper:
		return fmt.Errorf("usbip: speed %d", d.Speed)
	case d.BusNum == 0 || d.BusNum > 0xffff || d.DevNum == 0 || d.DevNum > 0xffff:
		return fmt.Errorf("usbip: device %d-%d", d.BusNum, d.DevNum)
	}
	return nil
}

func (d DeviceInfo) marshal() []byte {
	b := make([]byte, deviceSize)
	copy(b, "/vmchamp/"+d.BusID())
	copy(b[pathSize:], d.BusID())
	o := pathSize + busIDSize
	be.PutUint32(b[o:], d.BusNum)
	be.PutUint32(b[o+4:], d.DevNum)
	be.PutUint32(b[o+8:], d.Speed)
	be.PutUint16(b[o+12:], d.Vendor)
	be.PutUint16(b[o+14:], d.Product)
	be.PutUint16(b[o+16:], d.BCDDevice)
	b[o+18], b[o+19], b[o+20] = d.Class, d.SubClass, d.Protocol
	b[o+21], b[o+22], b[o+23] = d.ConfigValue, d.NumConfigs, d.NumInterfaces
	return b
}

func unmarshalDevice(b []byte) DeviceInfo {
	o := pathSize + busIDSize
	return DeviceInfo{
		BusNum: be.Uint32(b[o:]), DevNum: be.Uint32(b[o+4:]), Speed: be.Uint32(b[o+8:]),
		Vendor: be.Uint16(b[o+12:]), Product: be.Uint16(b[o+14:]), BCDDevice: be.Uint16(b[o+16:]),
		Class: b[o+18], SubClass: b[o+19], Protocol: b[o+20],
		ConfigValue: b[o+21], NumConfigs: b[o+22], NumInterfaces: b[o+23],
	}
}

var be = binary.BigEndian

// opHeader is the handshake's header: version, code, status.
func opHeader(code uint16, status uint32) []byte {
	b := make([]byte, 8)
	be.PutUint16(b, Version)
	be.PutUint16(b[2:], code)
	be.PutUint32(b[4:], status)
	return b
}

// readOpHeader reads a handshake header and checks version and code.
func readOpHeader(r io.Reader, code uint16) (status uint32, err error) {
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, fmt.Errorf("usbip: handshake: %w", err)
	}
	if v := be.Uint16(b[:]); v != Version {
		return 0, fmt.Errorf("usbip: version %#04x", v)
	}
	if c := be.Uint16(b[2:]); c != code {
		return 0, fmt.Errorf("usbip: operation %#04x, want %#04x", c, code)
	}
	return be.Uint32(b[4:]), nil
}

// header is a command's 48-byte header, decoded.
type header struct {
	Command, Seq, DevID, Dir, EP uint32
	// CMD_SUBMIT
	Flags     uint32
	Length    int32
	StartFr   int32
	NumPacket int32
	Interval  int32
	Setup     [8]byte
	// CMD_UNLINK
	UnlinkSeq uint32
}

func readHeader(r io.Reader) (header, error) {
	var b [headerSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return header{}, err
	}
	h := header{
		Command: be.Uint32(b[0:]), Seq: be.Uint32(b[4:]), DevID: be.Uint32(b[8:]),
		Dir: be.Uint32(b[12:]), EP: be.Uint32(b[16:]),
	}
	switch h.Command {
	case cmdSubmit, retSubmit:
		h.Flags = be.Uint32(b[20:])
		h.Length = int32(be.Uint32(b[24:]))
		h.StartFr = int32(be.Uint32(b[28:]))
		h.NumPacket = int32(be.Uint32(b[32:]))
		h.Interval = int32(be.Uint32(b[36:]))
		copy(h.Setup[:], b[40:48])
	case cmdUnlink, retUnlink:
		h.UnlinkSeq = be.Uint32(b[20:])
	}
	return h, nil
}

// retSubmitHeader is RET_SUBMIT's header for seq.
func retSubmitHeader(seq uint32, status int32, actual int) []byte {
	b := make([]byte, headerSize)
	be.PutUint32(b[0:], retSubmit)
	be.PutUint32(b[4:], seq)
	be.PutUint32(b[20:], uint32(status))
	be.PutUint32(b[24:], uint32(actual))
	return b
}

// retUnlinkHeader is RET_UNLINK's header for seq.
func retUnlinkHeader(seq uint32, status int32) []byte {
	b := make([]byte, headerSize)
	be.PutUint32(b[0:], retUnlink)
	be.PutUint32(b[4:], seq)
	be.PutUint32(b[20:], uint32(status))
	return b
}

// ErrClosed: the other end closed the connection.
var ErrClosed = errors.New("usbip: connection closed")
