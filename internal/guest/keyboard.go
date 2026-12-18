package guest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Keyboard is an XKB keyboard layout with its variant ("de",
// "nodeadkeys"): the host's, which the session on a GPU screen takes
// (the viewer sends keys by position, the guest's layout reads them).
type Keyboard struct{ Layout, Variant string }

var (
	kbLayoutRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{1,15}$`)
	kbVariantRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// ParseKeyboard reads LAYOUT or LAYOUT:VARIANT (Keyboard.String).
func ParseKeyboard(s string) (Keyboard, error) {
	l, v, _ := strings.Cut(s, ":")
	if !kbLayoutRE.MatchString(l) || v != "" && !kbVariantRE.MatchString(v) {
		return Keyboard{}, fmt.Errorf("%q is not a keyboard layout (as de or de:nodeadkeys)", s)
	}
	return Keyboard{l, v}, nil
}

// String is LAYOUT or LAYOUT:VARIANT, "" for none.
func (k Keyboard) String() string {
	if k.Variant == "" {
		return k.Layout
	}
	return k.Layout + ":" + k.Variant
}

// keyboardFile is where start leaves the layout for the session, in the
// user's runtime dir.
const keyboardFile = "vmchamp-keyboard"

// writeKeyboard leaves kb in dir for the session's next start.
func writeKeyboard(dir string, kb Keyboard) error {
	if dir == "" {
		return errors.New("no runtime dir")
	}
	p := filepath.Join(dir, keyboardFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(kb.String()+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// readKeyboard is what writeKeyboard left in dir.
func readKeyboard(dir string) (Keyboard, bool) {
	b, err := os.ReadFile(filepath.Join(dir, keyboardFile))
	if err != nil {
		return Keyboard{}, false
	}
	kb, err := ParseKeyboard(strings.TrimSpace(string(b)))
	return kb, err == nil
}
