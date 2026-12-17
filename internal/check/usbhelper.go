package check

import (
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// helperFacts are what helperItems shows of the Mac's USB helper.
type helperFacts struct {
	Installed bool
	// Current: the installed one is this vmchamp's (the same bytes as the
	// bundle's vmchamp-usbd); Unused: no saved project has devices.
	Current, Unused bool
}

// helperItems are the USB helper's rows on a Mac: its two files (vmchamp's
// own system files), and what self repair would do about it.
func helperItems(f helperFacts) []Item {
	if !f.Installed {
		return nil
	}
	items := []Item{{Status: Info, Label: "system files", Detail: usb.HelperBin + ", " + usb.HelperPlist + " · the USB helper",
		Brief: "USB helper", Show: true, Hint: "vmchamp's files, written with sudo after asking · vmchamp self repair removes them when no project has devices"}}
	switch {
	case f.Unused:
		items = append(items, Item{Status: Info, Label: "usb helper", Detail: "no project has devices", Brief: "unused USB helper",
			Show: true, Hint: "vmchamp self repair · removes it"})
	case !f.Current:
		items = append(items, Item{Status: Warn, Label: "usb helper", Detail: "another vmchamp's", Brief: "old USB helper",
			Hint: "vmchamp self repair · puts in this vmchamp's"})
	}
	return items
}
