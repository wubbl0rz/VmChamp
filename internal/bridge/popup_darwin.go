package bridge

import (
	"bytes"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/popup"
)

// popupShowWait is how long an osascript dialog may fail before Popup
// takes it as shown: osascript says nothing while the dialog is up, and
// one that cannot show (no GUI session: "No user interaction allowed")
// fails at once. popupTimeout is how long the dialog waits for the user.
var popupShowWait, popupTimeout = 1500 * time.Millisecond, 5 * time.Minute

// popupScript is the dialog of a popup: display dialog of Standard
// Additions, which osascript shows itself (no System Events, no
// Automation prompt), brought to the front, with one button, OK, as the
// Linux window has. Title, text and timeout come as argv, never inside
// the script. It prints "gave up" or "button:LABEL".
var popupScript = []string{
	"on run argv",
	"activate",
	`set r to display dialog (item 2 of argv) with title (item 1 of argv) buttons {"OK"} default button "OK" giving up after ((item 3 of argv) as integer)`,
	`if gave up of r then return "gave up"`,
	`return "button:" & (button returned of r)`,
	"end run",
}

// Popup shows body (NoticeText's) from machine, label (NoticeLabel's)
// in the title, as a dialog of osascript with one button, OK. It is
// NoticePopup once osascript runs popupShowWait without failing (or
// ended with an answer before), else NoticeNone and why; done gets what
// the user did once the dialog is gone (or after popupTimeout). One
// dialog per machine at a time: while one is open another is a
// NoticeNone.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	d.popMu.Lock()
	if d.popOpen {
		d.popMu.Unlock()
		return NoticeNone, "a popup of this machine is open"
	}
	d.popOpen = true
	d.popMu.Unlock()
	closed := func() {
		d.popMu.Lock()
		d.popOpen = false
		d.popMu.Unlock()
	}
	title := popup.Request{Machine: machine, Label: label}.Title()
	secs := int(popupTimeout / time.Second)
	cmd := exec.Command(d.osascript, osascriptArgs(popupScript, title, body, strconv.Itoa(secs))...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitWriter{w: &stdout, n: 4 << 10}
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	// A child that keeps the pipes open must not hold Wait.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		closed()
		return NoticeNone, "starting osascript: " + clip(cleanLine(err.Error()), 160)
	}
	// The dialog gives up by itself; this ends an osascript that hangs.
	kill := time.AfterFunc(popupTimeout+15*time.Second, func() { cmd.Process.Kill() })
	ended := make(chan string, 1)
	go func() {
		err := cmd.Wait()
		kill.Stop()
		closed()
		ended <- dialogResult(stdout.String(), stderr.String(), err)
	}()
	timer := time.NewTimer(popupShowWait)
	defer timer.Stop()
	select {
	case r := <-ended:
		if !strings.HasPrefix(r, "the user pressed") && !strings.HasPrefix(r, "closed") {
			return NoticeNone, "the dialog failed: " + r
		}
		if done != nil {
			go done(r)
		}
	case <-timer.C:
		go func() {
			r := <-ended
			if done != nil {
				done(r)
			}
		}()
	}
	return NoticePopup, ""
}

// dialogResult reads how osascript ended popupScript, in the words of
// the Linux popup's result: "the user pressed ok", "closed without an
// answer (timeout|escape)", else why it failed.
func dialogResult(stdout, stderr string, err error) string {
	out := strings.TrimSpace(stdout)
	switch {
	case err == nil && out == "gave up":
		return "closed without an answer (" + popup.ClosedTimeout + ")"
	case err == nil && strings.HasPrefix(out, "button:"):
		return "the user pressed " + strings.ToLower(strings.TrimPrefix(out, "button:"))
	case err != nil && strings.Contains(stderr, "(-128)"):
		// User canceled: Escape or Command-period.
		return "closed without an answer (" + popup.ClosedEscape + ")"
	case err != nil:
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "osascript failed: " + clip(cleanLine(msg), 160)
	}
	return fmt.Sprintf("osascript answered %q", clip(cleanLine(out), 60))
}
