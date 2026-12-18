package check

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func TestSystemFileItems(t *testing.T) {
	none := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	if its := systemFileItems(none, "max", nil); its != nil {
		t.Errorf("no file: %v", its)
	}
	// A vmchamp machine that runs vmchamp: the guest's own rule is not
	// the host's file, so no "lines not from vmchamp" (nightly2-F2).
	guest := func(p string) ([]byte, error) {
		if p == plan.GuestUSBRule {
			return []byte("SUBSYSTEM==\"usb\", OWNER=\"max\"\n"), nil
		}
		return nil, fs.ErrNotExist
	}
	if its := systemFileItems(guest, "max", nil); its != nil {
		t.Errorf("guest rule only: %v", its)
	}
	ant := usb.Spec{Vendor: 0x0fcf, Product: 0x1009}
	yubi := usb.Spec{Vendor: 0x1050, Product: 0x0407}
	content, _, _, _ := usb.UpdateRules("", "max", []usb.Spec{ant, yubi}, func(usb.Spec) bool { return true })
	read := func(p string) ([]byte, error) {
		if p != usb.RuleFile {
			t.Errorf("read %s", p)
		}
		return []byte(content), nil
	}
	// Every rule picked by a saved project: only the file's row.
	its := systemFileItems(read, "max", []usb.Spec{ant, yubi})
	if len(its) != 1 || !its[0].Show || !strings.Contains(its[0].Detail, "2 USB access rules, 2 for your user") {
		t.Errorf("all used: %+v", its)
	}
	// One no project picks: the usb access row, with self repair.
	its = systemFileItems(read, "max", []usb.Spec{yubi})
	if len(its) != 2 || its[1].Label != "usb access" || its[1].Detail != "1 rule no project uses" || its[1].Hint != "vmchamp self repair · removes it" || !its[1].Show {
		t.Errorf("one unused: %+v", its)
	}
	// Another user's rules are not this user's to count.
	if its = systemFileItems(read, "other", nil); len(its) != 1 {
		t.Errorf("other user: %+v", its)
	}
	for _, it := range its {
		for _, w := range []string{"yours", "given", "take", "back"} {
			if strings.Contains(it.Detail+it.Hint, w) {
				t.Errorf("%q in %+v", w, it)
			}
		}
	}
}
