//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The host side of the bridge, faked: the programs vmchamp-copy and
// vmchamp-open end up running on the host, on PATH before the real ones.
// Each writes what it got into the fake-out dir, where the tests look.
var fakes = map[string]string{
	// The clipboard (WAYLAND_DISPLAY is set): one file per copy.
	"wl-copy": `#!/bin/sh
f="$OUT/clip.$(date +%s%N).$$"
cat > "$f.tmp" && mv "$f.tmp" "$f"
`,
	// The desktop's notifications (vmchamp-copy): one line each, never
	// the user's desktop.
	"notify-send": `#!/bin/sh
echo "$*" >> "$OUT/notify.log"
`,
	// The editor (VMCHAMP_EDITOR=zed): one line per open.
	"zed": `#!/bin/sh
echo "$*" >> "$OUT/zed.log"
`,
	// JetBrains' path, should a test pick it; never the desktop's.
	"xdg-open": `#!/bin/sh
echo "$*" >> "$OUT/xdg-open.log"
`,
	// $EDITOR when a test sets none: changes nothing.
	"editor-none": `#!/bin/sh
exit 0
`,
}

// clipSlow is what vmchamp-copy says when the fake wl-copy did not finish
// within the bridge's time (bridge.CopyClipWait).
const clipSlow = "wl-copy did not finish within"

func writeFakes(bin, out string) error {
	for name, text := range fakes {
		text = strings.Replace(text, "#!/bin/sh\n", "#!/bin/sh\nOUT='"+out+"'\n", 1)
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// clipboards is what the fake wl-copy got, oldest first.
func clipboards() []string {
	files, _ := filepath.Glob(filepath.Join(live.fakeOut, "clip.*"))
	var all []string
	for _, f := range files {
		if strings.HasSuffix(f, ".tmp") {
			continue
		}
		if b, err := os.ReadFile(f); err == nil {
			all = append(all, string(b))
		}
	}
	return all
}

// copied tells whether the host clipboard got text (one copy of it).
func copied(text string) bool {
	for _, c := range clipboards() {
		if strings.TrimSpace(c) == text {
			return true
		}
	}
	return false
}

// waitCopied waits until the fake clipboard got text.
func waitCopied(t testing.TB, text string) {
	t.Helper()
	waitUntil(t, 20*time.Second, "the host clipboard to get "+text, func() (bool, string) {
		return copied(text), ""
	})
}

// editorOpened tells whether the fake zed opened ssh://alias+path.
func editorOpened(alias, path string) bool {
	b, _ := os.ReadFile(filepath.Join(live.fakeOut, "zed.log"))
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "ssh://"+alias+path {
			return true
		}
	}
	return false
}
