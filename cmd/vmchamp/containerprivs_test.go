package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// A container allows user namespaces only for features that need them
// (podman, chrome), and runs with no_new_privs when sudo is off and no
// feature needs a setuid helper (podman's newuidmap).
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

// status shows the container's privileges from its labels; none for a vm
// machine (no labels).
func TestContainerStatusLines(t *testing.T) {
	for _, c := range []struct {
		backend string
		labels  map[string]string
		want    []string
	}{
		{engine.BackendContainer, map[string]string{engine.UserNSLabel: "false", engine.NoNewPrivsLabel: "true"}, []string{"userns", "no", "podman and chrome turn them on", "setuid", "no extra rights"}},
		{engine.BackendContainer, map[string]string{engine.UserNSLabel: "true", engine.NoNewPrivsLabel: "false"}, []string{"userns", "yes", "rootless containers"}},
		{engine.BackendVM, map[string]string{engine.ProjectLabel: "/src/app"}, nil},
	} {
		var b strings.Builder
		for _, l := range containerStatusLines(&engine.Machine{Backend: c.backend, Labels: c.labels}) {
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
