package bridge

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Desktop shows notices to the user of the host (Config.Notice) in the
// Notification Center of macOS, through osascript (noticeScript). Such a
// notice has no buttons and cannot be taken back: a question names the
// command that answers it in its text (sshagent.QuestionText), and there
// is no Popup.
type Desktop struct {
	mu sync.Mutex // one osascript at a time
	// osascript is the program to run; tests change it.
	osascript string
}

// NewDesktop is the Desktop of the user vmchamp runs as.
func NewDesktop() *Desktop { return &Desktop{osascript: "/usr/bin/osascript"} }

// noticeWait bounds one osascript: a notice that hangs must not hang the
// bridge.
var noticeWait = 5 * time.Second

// Notice shows title and body (NoticeTitle's, NoticeText's). The way is
// NoticeDBus, the wire word for "the desktop's notification server",
// which machines already know; else NoticeNone and why.
func (d *Desktop) Notice(title, body string) (way, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.run(noticeScript, title, body); err != nil {
		return NoticeNone, err.Error()
	}
	return NoticeDBus, ""
}

// Question shows title and body as Notice does. A notice of osascript
// cannot be taken away, so end does nothing.
func (d *Desktop) Question(title, body string) (end func(), way, why string) {
	way, why = d.Notice(title, body)
	return func() {}, way, why
}

// Popup shows nothing: notices on macOS have no buttons. NoticeNone, so
// the request goes to Notice as on a Linux host without a display.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	return NoticeNone, "no popup on macOS (its notices have no buttons)"
}

// run runs script with args as argv within noticeWait: nil once
// osascript exited 0, else why not.
func (d *Desktop) run(script []string, args ...string) error {
	_, err := d.output(script, args...)
	return err
}

// output is run with what osascript wrote to stdout.
func (d *Desktop) output(script []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), noticeWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.osascript, osascriptArgs(script, args...)...)
	// A child that keeps the pipes open must not hold Wait either.
	cmd.WaitDelay = time.Second
	var stdout, stderr strings.Builder
	cmd.Stdout = &limitWriter{w: &stdout, n: 64 << 10}
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("osascript did not end within %s", noticeWait)
	case err != nil:
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New("osascript failed: " + clip(cleanLine(msg), 160))
	}
	return stdout.String(), nil
}
