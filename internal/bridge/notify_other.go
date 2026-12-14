//go:build !linux

package bridge

import "context"

// Desktop shows notices to the user of the host; only on Linux so far
// (notify_linux.go). Here: nobody to tell (macOS later: osascript).
type Desktop struct{}

// NewDesktop is the Desktop of the user vmchamp runs as.
func NewDesktop() *Desktop { return &Desktop{} }

// Notice shows nothing here.
func (d *Desktop) Notice(title, body string) (way, why string) {
	return NoticeNone, "notices need a Linux host so far"
}

// Popup shows nothing here.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	return NoticeNone, "the popup needs a Linux host so far"
}

// Ask shows nothing here: no buttons.
func (d *Desktop) Ask(ctx context.Context, title, body string, buttons [][2]string) (string, error) {
	return "", ErrNoButtons
}

// AskCan: no buttons here.
func (d *Desktop) AskCan(ctx context.Context) error { return ErrNoButtons }
