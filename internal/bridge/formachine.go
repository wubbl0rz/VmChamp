package bridge

import (
	"os"
	"os/user"
	"regexp"
	"strings"
	"sync"
)

// HostPath stands for a path of the host in a text for the machine.
const HostPath = "<host path>"

// hostWho is the host user's home and name, looked up once.
var hostWho = sync.OnceValues(func() (home, name string) {
	home, _ = os.UserHomeDir()
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return home, name
})

// pathRE is an absolute path (or one under ~) where a word starts:
// it ends at white space, quotes, brackets, a comma, a semicolon, a
// colon (as "path:3: error") or a backslash (an escape in JSON).
var pathRE = regexp.MustCompile(`(^|[\s"'(\[=<])(~?/[^\s"'()\[\],;:\\]*)`)

// ForMachine is s, a text of the host's that goes to the machine, without the
// host's paths (HostPath instead) and its user's name ("<user>") (security
// audit B8). The bridge logs the text in full.
func ForMachine(s string) string {
	home, name := hostWho()
	return forMachine(s, home, name)
}

func forMachine(s, home, name string) string {
	if home = strings.TrimSuffix(home, "/"); home != "" {
		s = strings.ReplaceAll(s, home, "~")
	}
	s = pathRE.ReplaceAllString(s, "${1}"+HostPath)
	if len(name) >= 3 {
		s = regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\b`).ReplaceAllString(s, "<user>")
	}
	return s
}
