package check

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func TestSystemFileItems(t *testing.T) {
	none := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	if its := systemFileItems(none, "max"); its != nil {
		t.Errorf("no file: %v", its)
	}
	ant := usb.Spec{Vendor: 0x0fcf, Product: 0x1009}
	content, _, _, _ := usb.UpdateRules("", "max", []usb.Spec{ant}, func(usb.Spec) bool { return true })
	its := systemFileItems(func(p string) ([]byte, error) {
		if p != usb.RuleFile {
			t.Errorf("read %s", p)
		}
		return []byte(content), nil
	}, "max")
	if len(its) != 1 || !its[0].Show || !strings.Contains(its[0].Detail, "1 USB device(s) given, 1 to you") {
		t.Errorf("%+v", its)
	}
}
