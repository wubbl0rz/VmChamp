package guest

import (
	"strings"
	"testing"
)

func TestNotHereReason(t *testing.T) {
	c := testCatalog(t)
	for _, x := range []struct {
		t    Target
		n    string
		want string
	}{
		{ubuntu24, "chromium", "not here: Ubuntu's chromium package"},
		{Target{ID: "gentoo", PM: "emerge"}, "build", "not here: has no entry for gentoo"},
	} {
		_, err := Resolve(c, []string{x.n}, x.t)
		if got := notHereReason(err, x.n, x.t); !strings.HasPrefix(got, x.want) {
			t.Errorf("%s %s: %q, want %q...", x.t, x.n, got, x.want)
		}
	}
}
