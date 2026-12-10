package check

import (
	"fmt"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// systemFileItems are vmchamp's own files outside the home that exist
// (setup writes them with sudo, after asking): today the udev rules of
// the USB devices it gave to users.
func systemFileItems(read func(string) ([]byte, error), user string) []Item {
	b, err := read(usb.RuleFile)
	if err != nil {
		return nil
	}
	gs, other := usb.ParseRules(string(b))
	mine := 0
	for _, g := range gs {
		if g.User == user {
			mine++
		}
	}
	d := fmt.Sprintf("%s · %d USB device(s) given, %d to you", usb.RuleFile, len(gs), mine)
	if len(other) > 0 {
		d += fmt.Sprintf(", %d line(s) not vmchamp's", len(other))
	}
	return []Item{{Status: Info, Label: "system files", Detail: d, Brief: usb.RuleFile, Show: true,
		Hint: "vmchamp's own, written with sudo after asking · vmchamp setup takes a device back (and the file) once no project picks it"}}
}

func readFile(p string) ([]byte, error) { return os.ReadFile(p) }
