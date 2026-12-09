package settings

import (
	"bufio"
	"context"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sudo: on unless the file says sudo=false, which alone is written; the
// machine records it (VM: a change is a new machine).
func TestSudoSetting(t *testing.T) {
	s, err := Parse([]byte("backend = \"container\"\n"))
	if err != nil || s.NoSudo || s.VM()["sudo"] != "true" {
		t.Fatalf("default: %+v %v", s, err)
	}
	if strings.Contains(string(s.Format("/p")), "sudo") {
		t.Errorf("sudo=true written:\n%s", s.Format("/p"))
	}
	s, err = Parse([]byte("backend = \"container\"\nsudo = false\n"))
	if err != nil || !s.NoSudo || s.VM()["sudo"] != "false" {
		t.Fatalf("sudo=false: %+v %v", s, err)
	}
	if !strings.Contains(string(s.Format("/p")), "\nsudo = false\n") {
		t.Errorf("sudo=false not written:\n%s", s.Format("/p"))
	}
	back, err := Parse(s.Format("/p"))
	if err != nil || !back.NoSudo {
		t.Errorf("round trip: %+v %v", back, err)
	}
	if _, err := Parse([]byte("backend = \"container\"\nsudo = \"maybe\"\n")); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("sudo=maybe: %v", err)
	}
	vm := Settings{Backend: engine.BackendVM, CPUs: 1, MemMiB: 512, NoSudo: true}
	if vm.VM()["sudo"] != "false" {
		t.Errorf("vm: %v", vm.VM())
	}
}

var sudoHost = Host{CPUs: 4, MemMiB: 8192, Features: []FeatureChoice{
	{Name: "build", Summary: "b"}, {Name: "docker", Summary: "d", Groups: []string{"docker"}}, {Name: "podman", Summary: "p"},
}}

// Without sudo no feature may put the user in a group.
func TestNoSudoConflict(t *testing.T) {
	s := Settings{Features: "build,docker"}
	if err := s.NoSudoConflict(sudoHost.GroupsOf); err != nil {
		t.Errorf("with sudo: %v", err)
	}
	s.NoSudo = true
	if err := s.NoSudoConflict(sudoHost.GroupsOf); err == nil || !strings.Contains(err.Error(), "feature docker") || !strings.Contains(err.Error(), "group docker") {
		t.Errorf("docker without sudo: %v", err)
	}
	s.Features = "build,podman"
	if err := s.NoSudoConflict(sudoHost.GroupsOf); err != nil {
		t.Errorf("podman without sudo: %v", err)
	}
}

// The form's sudo row: off takes docker out and locks it; set
// features with docker (KEY=VALUE) are refused.
func TestSudoRow(t *testing.T) {
	s := Proposal(Defaults(sudoHost), sudoHost)
	s.Features = "build,docker"
	rows := Rows(&s, sudoHost)
	var sudo, docker, first ui.Row
	for _, r := range rows {
		switch r.Label {
		case "sudo":
			sudo = r
		case "features":
			first = r
		}
	}
	for _, r := range first.Sub {
		if r.Label == "docker" {
			docker = r
		}
	}
	if sudo.Value() != "yes" || docker.Locked() != "" {
		t.Fatalf("sudo %q, docker locked %q", sudo.Value(), docker.Locked())
	}
	sudo.Move(-1)
	if !s.NoSudo || s.Features != "build" || sudo.Value() != "no" {
		t.Errorf("sudo off: %+v", s)
	}
	if !strings.Contains(docker.Locked(), "group docker") {
		t.Errorf("docker not locked: %q", docker.Locked())
	}
	if err := s.Set(sudoHost, "features", "docker podman"); err == nil || s.Features != "build" {
		t.Errorf("docker without sudo: %v, %s", err, s.Features)
	}
	if err := s.Set(sudoHost, "features", "podman"); err != nil || s.Features != "podman" {
		t.Errorf("podman: %v, %s", err, s.Features)
	}
	sudo.Move(1)
	if s.NoSudo || docker.Locked() != "" {
		t.Errorf("sudo on again: %+v", s)
	}
}

// The questions: sudo no, then docker refused until the answer is
// without it.
func TestAskSudo(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer, Network: engine.NetAll, Features: "docker"}
	in := "\n" + // network
		"n\n" + // sudo
		"docker\n" + // refused
		"podman\n"
	var out strings.Builder
	got, err := askRest(context.Background(), bufio.NewReader(strings.NewReader(in)), &out, s, sudoHost)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !got.NoSudo || got.Features != "podman" || !strings.Contains(out.String(), "group docker") {
		t.Errorf("got %+v\n%s", got, out.String())
	}
}

// Rootless containers in a container machine: refused on a rootless
// Podman engine; fine on rootful Docker and in a vm (alma8: the
// feature's requires).
func TestNestedContainersMisfit(t *testing.T) {
	of := func(n string) (*guest.Requires, bool) {
		switch n {
		case "podman":
			return &guest.Requires{UserNS: true, Setuid: true}, true
		case "chrome":
			return &guest.Requires{UserNS: true}, true
		}
		return nil, true
	}
	for _, c := range []struct {
		s        Settings
		rootless bool
		want     string
	}{
		{Settings{Backend: engine.BackendContainer, Features: "build,podman"}, false, ""},
		{Settings{Backend: engine.BackendContainer, Features: "build,podman"}, true, "feature podman does not fit a container machine on rootless Podman"},
		{Settings{Backend: engine.BackendContainer, Features: "chrome"}, true, ""},
		{Settings{Backend: engine.BackendContainer, Distro: "alma9", Features: "podman"}, false, ""},
		{Settings{Backend: engine.BackendVM, Distro: "alma8", Features: "podman"}, true, ""},
	} {
		err := c.s.NestedContainersMisfit(of, engine.EngineCaps{Podman: true, Rootless: c.rootless})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%+v rootless %v: %v", c.s, c.rootless, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "vmchamp setup")):
			t.Errorf("%+v rootless %v: %v, want %q", c.s, c.rootless, err, c.want)
		}
	}
}

// TestSudoHelp: the warning about root in the machine shows on backend
// container only, and the help stays short.
func TestSudoHelp(t *testing.T) {
	if h := SudoHelp(engine.BackendContainer, Host{}); !strings.Contains(h, "root on the host") {
		t.Errorf("docker: %q lacks the warning", h)
	}
	if h := SudoHelp(engine.BackendVM, Host{}); strings.Contains(h, "Docker") {
		t.Errorf("vm: %q has the docker warning", h)
	}
	for _, h := range []string{networkHelp, SudoHelp(engine.BackendContainer, Host{})} {
		if len([]rune(h)) > 160 {
			t.Errorf("help of %d chars, want at most two lines: %q", len([]rune(h)), h)
		}
	}
}
