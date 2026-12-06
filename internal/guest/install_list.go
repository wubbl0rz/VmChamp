package guest

import "strings"

// notHereReason is what --list says of feature n that Resolve refuses
// on t (err), without the name and target its line has already.
func notHereReason(err error, n string, t Target) string {
	s := err.Error()
	for _, p := range []string{n + " is not for " + t.String() + ": ", "feature " + n + " ", n + ": ", n + " "} {
		if r, ok := strings.CutPrefix(s, p); ok {
			return "not here: " + r
		}
	}
	return "not here: " + s
}
