package check

import (
	"fmt"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// systemFileItems are vmchamp's own files outside the home that exist
// (setup writes them with sudo, after asking): today the USB access
// rules, and a row for those of user no saved project picks (named:
// the devices the saved projects pick), which self repair removes.
func systemFileItems(read func(string) ([]byte, error), user string, named []usb.Spec) []Item {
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
	d := fmt.Sprintf("%s · %s, %d for your user", usb.RuleFile, plural(len(gs), "USB access rule"), mine)
	if len(other) > 0 {
		d += fmt.Sprintf(", %s not from vmchamp", plural(len(other), "line"))
	}
	items := []Item{{Status: Info, Label: "system files", Detail: d, Brief: usb.RuleFile, Show: true,
		Hint: "a vmchamp file, written with sudo after asking · vmchamp self repair removes the rules no project uses"}}
	if n := len(usb.UnusedRules(string(b), user, named)); n > 0 {
		it := "it"
		if n > 1 {
			it = "them"
		}
		items = append(items, Item{Status: Info, Label: "usb access", Detail: plural(n, "rule") + " no project uses",
			Brief: plural(n, "unused rule"), Show: true, Hint: "vmchamp self repair · removes " + it})
	}
	return items
}

func readFile(p string) ([]byte, error) { return os.ReadFile(p) }
