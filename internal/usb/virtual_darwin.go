//go:build usbvirtual

package usb

// A vmchamp built with the tag usbvirtual lists the USB helper's software
// devices (package usbd, Virtual) as plugged in: the
// live test of an installed helper started with --virtual, on a Mac
// without a device. Never in a release.
func init() {
	for i, d := range []Device{
		{Port: "fe100000", Product: 1, Serial: "VMCHAMP0001", Name: "virtual serial port", Class: "serial"},
		{Port: "fe300000", Product: 2, Serial: "VMCHAMP0002", Name: "virtual stick", Class: "storage"},
		{Port: "fe400000", Product: 3, Serial: "VMCHAMP0002", Name: "virtual USB 3 stick", Class: "storage"},
		{Port: "fe500000", Product: 4, Name: "virtual broken microphone", Class: "audio"},
	} {
		d.Bus, d.Addr, d.Vendor, d.Maker = 0xfe, i+1, 0x1209, "vmchamp"
		testDevices = append(testDevices, d)
	}
}
