package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// A container machine allows user namespaces only for a feature that
// needs them (podman, chrome), and runs with no_new_privs when sudo is
// off and no feature needs a setuid helper (podman's newuidmap).
func TestContainerPrivs(t *testing.T) {
	cat, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		features       string
		noSudo         bool
		userns, noPriv bool
	}{
		{"", false, false, false},
		{"", true, false, true},
		{"build,mise", true, false, true},
		{"chrome", true, true, true},
		{"chrome", false, true, false},
		{"build,podman", true, true, false},
		{"podman", false, true, false},
	} {
		s := &settings.Settings{Backend: engine.BackendContainer, Features: c.features, NoSudo: c.noSudo}
		if u, n := containerPrivs(s, cat); u != c.userns || n != c.noPriv {
			t.Errorf("features %q sudo no %v: userns %v no-new-privileges %v", c.features, c.noSudo, u, n)
		}
	}
}

// status says what the container allows, from its labels; one of an
// older vmchamp, without them, nothing.
func TestContainerStatusLines(t *testing.T) {
	for _, c := range []struct {
		labels map[string]string
		want   []string
	}{
		{map[string]string{engine.UserNSLabel: "false", engine.NoNewPrivsLabel: "true"}, []string{"userns", "no", "unshare -U refused", "setuid", "no-new-privileges"}},
		{map[string]string{engine.UserNSLabel: "true", engine.NoNewPrivsLabel: "false"}, []string{"userns", "yes", "a feature needs them"}},
		{nil, nil},
	} {
		var b strings.Builder
		for _, l := range containerStatusLines(&engine.Machine{Backend: engine.BackendContainer, Labels: c.labels}) {
			b.WriteString(l.key + " " + l.value + "\n")
		}
		got := b.String()
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%v: no %q in %q", c.labels, w, got)
			}
		}
		if c.want == nil && got != "" || c.labels[engine.NoNewPrivsLabel] == "false" && strings.Contains(got, "setuid") {
			t.Errorf("%v: %q", c.labels, got)
		}
	}
}
