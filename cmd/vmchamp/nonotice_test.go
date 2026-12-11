package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// noticeIdents are what sending a desktop notice takes (bridge.Desktop,
// its Notice, the notice texts).
var noticeIdents = []string{"notice", "Notice", "NewDesktop", "NoticeText", "NoticeTitle", "MachineNoticeTitle"}

// usesNotice is the first notice identifier n refers to, "" if none.
func usesNotice(n ast.Node) string {
	found := ""
	ast.Inspect(n, func(x ast.Node) bool {
		if id, ok := x.(*ast.Ident); ok && found == "" {
			for _, w := range noticeIdents {
				if id.Name == w {
					found = w
				}
			}
		}
		return found == ""
	})
	return found
}

// No desktop notice for an ask from the machine or a USB device's state
// (too many notices, user 2026-12-11, F95; until notices get buttons of
// their own): askrule.go and devices.go send none, and the bridge hands
// neither watchDevices nor netAnswer a way to. The state stays in the
// bridge log and in vmchamp status (TestDevicesStateInStatus); an open
// ask in status and ls (TestAskInStatusAndLs).
func TestAsksAndDevicesSendNoNotice(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range []string{"askrule.go", "devices.go"} {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if w := usesNotice(f); w != "" {
			t.Errorf("%s uses %s: no notices from it", name, w)
		}
	}
	f, err := parser.ParseFile(fset, "bridge.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	ast.Inspect(f, func(x ast.Node) bool {
		c, ok := x.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := c.Fun.(*ast.Ident); ok && (id.Name == "watchDevices" || id.Name == "netAnswer") {
			calls++
			for _, a := range c.Args {
				if w := usesNotice(a); w != "" {
					t.Errorf("bridge.go hands %s %s", id.Name, w)
				}
			}
		}
		return true
	})
	if calls != 2 {
		t.Fatalf("%d calls of watchDevices and netAnswer in bridge.go, want 2", calls)
	}
}

// A device the vm cannot take yet (no USB controller) shows in vmchamp
// status, now that no notice says it.
func TestDevicesStateInStatus(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	p := project.At(t.TempDir())
	d := usb.Device{Vendor: 0x0fcf, Product: 0x1009, Bus: 1, Addr: 2, Name: "ANT Stick"}
	sp, err := usb.ParseSpec("0fcf:1009")
	if err != nil {
		t.Fatal(err)
	}
	m := usb.Match{Spec: sp, Device: &d, Count: 1}
	sts := deviceStates([]usb.Match{m}, []usb.Match{m}, engine.USBSync{}, engine.ErrNoUSBController)
	file, err := p.DevicesFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	writeDeviceStates(file, sts, t.Logf)
	got := devicesLine(p, &settings.Settings{Devices: "0fcf:1009"}, true)
	if !strings.Contains(got, "comes with the next start, the machine has no USB controller yet") {
		t.Fatalf("status: %q (%+v)", got, sts)
	}
}
