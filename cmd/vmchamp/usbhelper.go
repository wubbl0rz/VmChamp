package main

// The USB helper on a Mac (package usbd): a root daemon launchd starts when
// vmchamp asks for it. vmchamp setup installs it with sudo, after a question,
// where Linux adds a udev rule; self repair takes it back when no project
// has devices any more, or puts in this vmchamp's copy over an older one.
// Its two files are vmchamp's own: usb.HelperBin and usb.HelperPlist.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// helperPlist is the launchd job: the helper (vmchamp-krun's usbd) for the
// user uid, started at the first connection to its socket, which only uid
// may use (the helper checks the peer).
func helperPlist(uid int) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + usb.HelperLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + usb.HelperBin + `</string>
		<string>usbd</string>
		<string>--uid</string>
		<string>` + strconv.Itoa(uid) + `</string>
	</array>
	<key>Sockets</key>
	<dict>
		<key>Listeners</key>
		<dict>
			<key>SockPathName</key>
			<string>` + usb.HelperSocket + `</string>
			<key>SockPathMode</key>
			<integer>438</integer>
		</dict>
	</dict>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`
}

// helperStep is one sudo command; Optional ones may fail (an unload of a
// job that is not loaded).
type helperStep struct {
	Args     []string
	Stdin    string
	Optional bool
}

var helperUnload = helperStep{Args: []string{"launchctl", "bootout", "system/" + usb.HelperLabel}, Optional: true}

// helperInstallSteps put src (the helper of this vmchamp) in place for uid
// and (re)load it.
func helperInstallSteps(src string, uid int) []helperStep {
	return []helperStep{
		helperUnload,
		// A fresh Mac has no PrivilegedHelperTools yet (other apps' helpers
		// share it: the removal leaves it).
		{Args: []string{"install", "-d", "-o", "root", "-g", "wheel", "-m", "0755", filepath.Dir(usb.HelperBin)}},
		{Args: []string{"install", "-o", "root", "-g", "wheel", "-m", "0755", src, usb.HelperBin}},
		// macOS's install reads no pipe (/dev/stdin): tee writes it, root's
		// in a dir of wheel, so root:wheel.
		{Args: []string{"tee", usb.HelperPlist}, Stdin: helperPlist(uid)},
		{Args: []string{"chmod", "0644", usb.HelperPlist}},
		{Args: []string{"launchctl", "bootstrap", "system", usb.HelperPlist}},
	}
}

// helperRemoveSteps unload the helper and remove its files.
func helperRemoveSteps() []helperStep {
	// launchd leaves the socket behind; the dir install made goes only empty.
	return []helperStep{helperUnload, {Args: []string{"rm", "-f", "--", usb.HelperPlist, usb.HelperBin, usb.HelperSocket}},
		{Args: []string{"rmdir", filepath.Dir(usb.HelperBin)}, Optional: true}}
}

// helperHelp is steps as commands for the user to run.
func helperHelp(steps []helperStep) string {
	var ls []string
	for _, s := range steps {
		var ws []string
		for _, a := range s.Args {
			ws = append(ws, shq.Word(a))
		}
		l := "sudo " + strings.Join(ws, " ")
		if s.Stdin != "" {
			l += " >/dev/null <<'EOF'\n" + strings.TrimRight(s.Stdin, "\n") + "\nEOF"
		}
		if s.Optional {
			l += " 2>/dev/null || true" // also where the steps are joined with &&
		}
		ls = append(ls, l)
	}
	return strings.Join(ls, "\n")
}

// runSudoSteps runs steps with sudo in the foreground; TestMain makes it
// fail, so no test can ever run sudo.
var runSudoSteps = sudoSteps

func sudoSteps(ctx context.Context, steps []helperStep) error {
	for _, s := range steps {
		c := exec.CommandContext(ctx, "sudo", append([]string{"-p", "[sudo] password for %u (vmchamp): ", "--"}, s.Args...)...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, io.Discard, os.Stderr
		if s.Stdin != "" {
			c.Stdin = strings.NewReader(s.Stdin)
		}
		if s.Optional {
			c.Stderr = io.Discard
		}
		if err := c.Run(); err != nil && !s.Optional {
			return fmt.Errorf("sudo %s: %w", strings.Join(s.Args, " "), err)
		}
	}
	return nil
}

// helperState is what the Mac has of the helper.
type helperState int

const (
	helperNone helperState = iota
	helperOld              // another build than this vmchamp's
	helperCurrent
)

// helperNow tells, by the files, whether the helper is there and this
// vmchamp's (the same bytes as its own copy).
func helperNow(src string) helperState {
	if !usb.HelperInstalled() {
		return helperNone
	}
	if src == "" || !sameFile(src, usb.HelperBin) {
		return helperOld
	}
	return helperCurrent
}

func sameFile(a, b string) bool {
	sum := func(p string) []byte {
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil
		}
		return h.Sum(nil)
	}
	x, y := sum(a), sum(b)
	return x != nil && bytes.Equal(x, y)
}

// addHelper is addDevices on a Mac: the helper, when a device s picks
// needs it and it is not there.
func addHelper(ctx context.Context, s *settings.Settings, h settings.Host, ask bool, noUSBYet func() bool) error {
	if len(settings.DevicesWithoutAccess(s, h)) == 0 {
		return nil
	}
	src, err := helperSource()
	if err != nil {
		return fmt.Errorf("the USB helper: %w", err)
	}
	steps := helperInstallSteps(src, os.Getuid())
	if !ask {
		ui.Warn(os.Stdout, "a vm gets USB devices on a Mac through vmchamp's USB helper: vmchamp setup asks to install it, or run this:")
		fmt.Println(ui.Cyan(helperHelp(steps)))
		return nil
	}
	q := "a vm gets USB devices through vmchamp's USB helper, a root daemon of launchd: let sudo install it (" +
		usb.HelperBin + ", " + usb.HelperPlist + ")?"
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, true)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("nothing changed" + ui.Aside("the next vmchamp setup asks again"))
		return nil
	}
	if err := runSudoSteps(ctx, steps); err != nil {
		return fmt.Errorf("the USB helper: %w", err)
	}
	when := "a running machine gets them in a moment"
	if noUSBYet() {
		when = "the running machine gets them with its next start"
	}
	fmt.Println(cmp.Or(s.Name, "the machine") + " can use USB devices now" + ui.Aside(when))
	return nil
}
