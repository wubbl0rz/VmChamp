package guest

import (
	"os"
	"slices"
	"testing"
	"time"
)

// dnf groups (@id): dnf5 and dnf4 list the installed ones otherwise.
func TestDnfGroups(t *testing.T) {
	old := queryCmd
	t.Cleanup(func() { queryCmd = old })
	out := ""
	queryCmd = func(argv ...string) ([]byte, error) {
		if argv[0] == "rpm" {
			return nil, nil
		}
		return []byte(out), nil
	}
	fakeRoot(t, map[string]string{"/usr/bin/dnf5": ""})
	out = "ID                   Name              Installed\ndevelopment-tools    Development Tools       yes\n"
	if m := dnfMissing([]string{"@development-tools", "gcc"}); len(m) != 0 {
		t.Errorf("dnf5: missing %v", m)
	}
	fakeRoot(t, map[string]string{"/usr/bin/dnf": ""})
	out = "Available Environment Groups:\n   Server (server-product-environment)\nInstalled Groups:\n   Development Tools (development)\nAvailable Groups:\n   Other (other)\n"
	if m := dnfMissing([]string{"@development", "@other", "@server-product-environment"}); !slices.Equal(m, []string{"@other", "@server-product-environment"}) {
		t.Errorf("dnf4: missing %v", m)
	}
}

// apt's lists: missing or old ones are updated first.
func TestAptListsStale(t *testing.T) {
	fakeRoot(t, nil)
	if !aptListsStale() {
		t.Error("no lists: not stale")
	}
	const f = "/var/lib/apt/lists/deb.debian.org_debian_dists_trixie_main_binary-amd64_Packages"
	write(t, f, "x")
	if aptListsStale() {
		t.Error("fresh lists: stale")
	}
	old := time.Now().Add(-2 * aptFresh)
	if err := os.Chtimes(path(f), old, old); err != nil {
		t.Fatal(err)
	}
	if !aptListsStale() {
		t.Error("old lists: not stale")
	}
}
