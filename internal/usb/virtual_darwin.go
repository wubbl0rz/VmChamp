//go:build usbvirtual

package usb

// A vmchamp built with the tag usbvirtual lists the USB helper's software
// serial port (package usbd, Virtual at VirtualLocation) as plugged in: the
// live test of an installed helper started with --virtual, on a Mac
// without a device. Never in a release.
func init() {
	testDevices = append(testDevices, Device{Bus: 0xfe, Addr: 1, Port: "fe100000", Vendor: 0x1209, Product: 0x0001,
		Serial: "VMCHAMP0001", Maker: "vmchamp", Name: "virtual serial port", Class: "serial"})
}
