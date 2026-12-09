//go:build vmlive

package e2e

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// fakes stand in on PATH for the host programs the bridge runs; each logs
// what it got into the fake-out dir.
var fakes = map[string]string{
	// The clipboard (WAYLAND_DISPLAY is set): one file per copy.
	"wl-copy": `#!/bin/sh
f="$OUT/clip.$(date +%s%N).$$"
cat > "$f.tmp" && mv "$f.tmp" "$f"
`,
	// The editor (VMCHAMP_EDITOR=zed): one line per open.
	"zed": `#!/bin/sh
echo "$*" >> "$OUT/zed.log"
`,
	// JetBrains' path, should a test pick it; never the real desktop.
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

// startFakeBus starts a session bus of the run's own, a dbus-daemon
// listening on sock with its config in dir, and a notification server
// on it in this process that writes "TITLE | BODY" to notify.log in out
// for each notice. The bridge's notices go there (environ's
// DBUS_SESSION_BUS_ADDRESS), never to the user's desktop, nor, with D-Bus
// answering, to the user's terminal. cleanup's killUnder ends the
// daemon (its config is under the root).
func startFakeBus(dir, sock, out string) (addr string, err error) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		return "", fmt.Errorf("no dbus-daemon: the bridge's notices need a fake notification server (install dbus-daemon, Debian's dbus-daemon package)")
	}
	conf := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=`+sock+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o644); err != nil {
		return "", err
	}
	cmd := exec.Command("dbus-daemon", "--nofork", "--print-address", "--config-file="+conf)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go cmd.Wait()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("dbus-daemon printed no address: %v", err)
	}
	addr = strings.TrimSpace(line)
	c, err := dbus.Connect(addr)
	if err != nil {
		return "", err
	}
	const name, path = "org.freedesktop.Notifications", "/org/freedesktop/Notifications"
	if err := c.Export(&fakeNotifications{log: filepath.Join(out, "notify.log")}, path, name); err != nil {
		return "", err
	}
	if r, err := c.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		return "", fmt.Errorf("the fake notification server did not get its name: %v %v", r, err)
	}
	return addr, nil
}

// fakeNotifications is the notification server of startFakeBus.
type fakeNotifications struct {
	mu  sync.Mutex
	log string
	id  uint32
}

func (f *fakeNotifications) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"body"}, nil
}

func (f *fakeNotifications) Notify(app string, replaces uint32, icon, title, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fh, err := os.OpenFile(f.log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644); err == nil {
		fmt.Fprintf(fh, "%s | %s\n", title, body)
		fh.Close()
	}
	f.id++
	return f.id, nil
}
