//go:build !linux

package bridge

// Desktop shows notices to the user of the host; only on Linux so far
// (notify_linux.go). Here: nobody to tell (macOS later: osascript).
type Desktop struct{}

// NewDesktop is the Desktop of the user vmchamp runs as.
func NewDesktop() *Desktop { return &Desktop{} }

// Notice shows nothing here.
func (d *Desktop) Notice(title, body string) (way, why string) {
	return NoticeNone, "notices need a Linux host so far"
}

// Question shows nothing here.
func (d *Desktop) Question(title, body string) (end func(), way, why string) {
	return func() {}, NoticeNone, "notices need a Linux host so far"
}

// Popup shows nothing here.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	return NoticeNone, "the popup needs a Linux host so far"
}
