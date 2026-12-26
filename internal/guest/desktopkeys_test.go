package guest

import (
	"strings"
	"testing"
)

// The viewer on a Mac sends Cmd+C and Cmd+V as Ctrl+Insert and
// Shift+Insert (tools/gpuview/cmdkeys.h): in xterm they have to be the
// clipboard's, its own Shift+Insert pastes PRIMARY.
func TestXtermInsertKeys(t *testing.T) {
	for _, w := range []string{"Ctrl <Key>Insert: copy-selection(CLIPBOARD)", "Shift <Key>Insert: insert-selection(CLIPBOARD)"} {
		if !strings.Contains(desktopResources, w) {
			t.Errorf("desktopResources without %q", w)
		}
	}
}
