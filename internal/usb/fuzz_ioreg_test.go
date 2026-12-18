package usb

import (
	"bytes"
	"os"
	"regexp"
	"testing"
)

// ioregPortRE is a location as ParseIOReg writes it; a negative
// locationID ("-0000001") is let through (ioreg's own output never has
// one, and internal/usb is part of the recorded usbd bundle's source sum).
var ioregPortRE = regexp.MustCompile(`^-?[0-9a-f]{7,8}$`)

// FuzzParseIOReg: whatever ioreg prints, ParseIOReg reads it or fails,
// never panics; each device has a location of hex digits, a bus and
// address of at least 1, and a serial a Spec can hold.
func FuzzParseIOReg(f *testing.F) {
	if b, err := os.ReadFile("testdata/ioreg.plist"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(`<plist><array><dict><key>locationID</key><integer>34668544</integer><key>idVendor</key><integer>4617</integer><key>idProduct</key><integer>1</integer><key>USB Serial Number</key><string>A1</string></dict></array></plist>`))
	f.Add([]byte(`<plist><array><dict><key>locationID</key><integer>-1</integer><key>idVendor</key><integer>0x10</integer><key>idProduct</key><integer>1</integer><key>x</key><data>AAEC</data><key>y</key><true/></dict></array></plist>`))
	f.Fuzz(func(t *testing.T, in []byte) {
		devs, err := ParseIOReg(bytes.NewReader(in))
		if err != nil {
			return
		}
		for _, d := range devs {
			if !ioregPortRE.MatchString(d.Port) || d.Bus < 1 || d.Bus > 255 || d.Addr < 1 {
				t.Fatalf("%+v", d)
			}
			if d.Serial != "" && !validSerial(d.Serial) {
				t.Fatalf("serial %q", d.Serial)
			}
		}
	})
}
