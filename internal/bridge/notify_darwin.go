package bridge

import (
	"context"
	"os/exec"
	"time"
)

// Desktop shows notices to the user of the host: in macOS's Notification
// Center, by osascript.
type Desktop struct{}

// NewDesktop is the Desktop of the user vmchamp runs as.
func NewDesktop() *Desktop { return &Desktop{} }

// noticeWait bounds a notice.
const noticeWait = 5 * time.Second

// noticeScript takes the title and the text as arguments: they come from
// the machine and are never part of the script.
const noticeScript = `on run argv
	display notification (item 2 of argv) with title (item 1 of argv)
end run`

// noticeArgs is osascript's argv for a notice. "--" ends its options: a
// title or text may start with "-".
func noticeArgs(title, body string) []string {
	return []string{"-e", noticeScript, "--", title, body}
}

// Notice shows title and body (NoticeTitle's, NoticeText's) and is the way
// it went: NoticeOSA, or NoticeNone and why.
func (d *Desktop) Notice(title, body string) (way, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), noticeWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", noticeArgs(title, body)...).CombinedOutput()
	if err != nil {
		return NoticeNone, "osascript: " + NoticeText(err.Error()+" "+string(out))
	}
	return NoticeOSA, ""
}

// Question shows title and body as Notice does. A notice that osascript
// posted cannot be taken back, so end does nothing.
func (d *Desktop) Question(title, body string) (end func(), way, why string) {
	way, why = d.Notice(title, body)
	return func() {}, way, why
}

// Popup shows nothing here:the request then goes to Notice.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	return NoticeNone, "the popup needs a Linux host so far"
}
