package usb

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParseIOReg(t *testing.T) {
	f, err := os.Open("testdata/ioreg.plist")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	devs, err := ParseIOReg(f)
	if err != nil {
		t.Fatal(err)
	}
	// The hub, the keyboard (boot protocol) and the mouse (usage pair) are
	// left out.
	if len(devs) != 2 {
		t.Fatalf("devices: %+v", devs)
	}
	acm := devs[0]
	if acm.Port != "02110000" || acm.Bus != 2 || acm.Addr != 3 || acm.ID() != "1209:0001" ||
		acm.Serial != "VMCHAMP0001" || acm.Class != "serial" || acm.Title() != "vmchamp test serial" {
		t.Fatalf("serial port: %+v", acm)
	}
	dfu := devs[1]
	if dfu.ID() != "0483:df11" || dfu.Serial != "" || dfu.Class != "dfu" {
		t.Fatalf("dfu board: %+v", dfu)
	}
}

// Devices behind hubs are only in the hub's subtree (ioreg -r lists no
// match below a match again, macOS 27.2): a USB-C hub is a USB 2 and a
// USB 3 hub, here each with another hub behind it.
func TestParseIORegHubs(t *testing.T) {
	f, err := os.Open("testdata/ioreg-hubs.plist")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	devs, err := ParseIOReg(f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range devs {
		got = append(got, strings.Join([]string{d.Port, d.Spec().String(), d.Title(), d.Class, strings.Join(d.Disks, ",")}, "|"))
	}
	want := []string{
		"01112000|0403:6001|FTDI FT232R USB UART|vendor|",
		"01211000|0781:5581:4C530001|SanDisk Ultra|storage|disk4",
		"02100000|17a0:0310|Samson Meteor Mic|audio+hid|",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestIsoLimit(t *testing.T) {
	for c, want := range map[string]string{
		"": "", "storage+hid": "", "audio+hid": "audio does not work in a vm on a Mac",
		"video+audio": "video and audio do not work in a vm on a Mac",
	} {
		if got := isoLimit(c); got != want {
			t.Errorf("%s: %q, want %q", c, got, want)
		}
	}
}

func TestParseIORegBad(t *testing.T) {
	for _, in := range []string{
		"", "<plist><dict></dict></plist>", "<plist><array><dict><key>idVendor</key><integer>x</integer></dict></array></plist>",
		strings.Repeat("<array>", 100) + strings.Repeat("</array>", 100),
	} {
		if _, err := ParseIOReg(strings.NewReader(in)); err == nil {
			t.Errorf("%.40q read", in)
		}
	}
}

// A negative locationID, vendor or product is no device: "-0000001" is no
// location and the IDs would wrap.
func TestParseIORegNegative(t *testing.T) {
	for _, kv := range []string{
		"<key>locationID</key><integer>-1</integer><key>idVendor</key><integer>0x10</integer><key>idProduct</key><integer>1</integer>",
		"<key>locationID</key><integer>34668544</integer><key>idVendor</key><integer>-1</integer><key>idProduct</key><integer>1</integer>",
		"<key>locationID</key><integer>34668544</integer><key>idVendor</key><integer>16</integer><key>idProduct</key><integer>-65535</integer>",
	} {
		devs, err := ParseIOReg(strings.NewReader("<plist><array><dict>" + kv + "</dict></array></plist>"))
		if err != nil || len(devs) != 0 {
			t.Fatalf("%s: %+v, %v", kv, devs, err)
		}
	}
}
