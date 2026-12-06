package main

import (
	"strings"
	"testing"
)

func TestNotAsRoot(t *testing.T) {
	old := geteuid
	t.Cleanup(func() { geteuid = old })
	t.Setenv("SUDO_USER", "")

	geteuid = func() int { return 1000 }
	if err := notAsRoot("start", nil); err != nil {
		t.Fatalf("not root: %v", err)
	}

	geteuid = func() int { return 0 }
	for _, c := range []string{"start", "scratch", "ls", "status", "logs", "setup", "stop", "pull", "rm", "filter", "network", "features", "unattended"} {
		err := notAsRoot(c, []string{"x"})
		if err == nil || !strings.HasPrefix(err.Error(), "not as root: ") || strings.Contains(err.Error(), "sudo") {
			t.Errorf("%s as root: %v", c, err)
		}
	}
	for _, c := range []string{"completion", "skill", "internal"} {
		if err := notAsRoot(c, nil); err != nil {
			t.Errorf("%s as root: %v", c, err)
		}
	}
	// self upgrade replaces only its own executable (sudo for
	// /usr/local/bin); self status does not run as root.
	if err := notAsRoot("self", []string{"upgrade"}); err != nil {
		t.Errorf("self upgrade as root: %v", err)
	}
	for _, sub := range []string{"status", "config"} {
		if err := notAsRoot("self", []string{sub}); err == nil {
			t.Errorf("self %s as root must fail", sub)
		}
	}
	if err := notAsRoot("status", []string{"--help"}); err != nil {
		t.Errorf("status --help as root: %v", err)
	}

	t.Setenv("SUDO_USER", "champ")
	if err := notAsRoot("start", nil); err == nil || !strings.HasSuffix(err.Error(), " (drop sudo)") {
		t.Errorf("under sudo: %v", err)
	}
}
