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

// BusAddress is none here.
func (d *Desktop) BusAddress() string { return "" }

// Ask asks nothing here (macOS later: osascript's display dialog).
func (d *Desktop) Ask(ctx context.Context, q Question) (<-chan SecretAnswer, string) {
	return nil, "desktop questions need a Linux host so far"
}
