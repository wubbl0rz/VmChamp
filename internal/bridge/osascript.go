package bridge

// noticeScript is the AppleScript of a notice on macOS: display
// notification of Standard Additions, which osascript runs itself (System
// Events would wait on an Automation prompt). Title and text come from
// the machine: they reach the script only as argv, never inside it.
var noticeScript = []string{
	"on run argv",
	"display notification (item 2 of argv) with title (item 1 of argv)",
	"end run",
}

// osascriptArgs are osascript's arguments for script with args as its
// argv; "--" ends osascript's options, so an argument that starts with
// "-" is no option.
func osascriptArgs(script []string, args ...string) []string {
	a := make([]string, 0, 2*len(script)+1+len(args))
	for _, l := range script {
		a = append(a, "-e", l)
	}
	a = append(a, "--")
	return append(a, args...)
}
