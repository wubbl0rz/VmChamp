package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// SELinux (weekly 2026-12-11, Fedora 45 vm): sshd-session may not
// connect to an Xvnc in xserver_t, so the desktop's forward closed at
// once; Xvnc starts with runcon in the user's unconfined_t, and only
// when the session runs in it (no SELinux, a container: plain Xvnc).
func TestDesktopSessionSELinux(t *testing.T) {
	if !strings.Contains(desktopSession, "\n$rc Xvnc :20 ") {
		t.Fatalf("Xvnc not started through $rc:\n%s", desktopSession)
	}
	i := strings.Index(desktopSession, "\nrc=\n")
	j := strings.Index(desktopSession, "\nesac\n")
	if i < 0 || j < i {
		t.Fatal("no SELinux check before Xvnc")
	}
	ctx := filepath.Join(t.TempDir(), "current")
	snippet := strings.ReplaceAll(desktopSession[i:j+6], "/proc/self/attr/current", ctx) + `echo "rc=$rc"`
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "runcon"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"unconfined_u:unconfined_r:unconfined_t:s0-s0:c0.c1023\x00": "rc=runcon -t unconfined_t --",
		"system_u:system_r:container_t:s0:c1,c2\x00":                "rc=",
		"": "rc=",
	} {
		os.Remove(ctx)
		if in != "" {
			if err := os.WriteFile(ctx, []byte(in), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		c := exec.Command("sh", "-c", snippet)
		c.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		out, err := c.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("context %q: %v %q, want %q", in, err, out, want)
		}
	}
}
