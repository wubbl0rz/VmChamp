package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A container machine's Setup checks that the user's systemd delegates
// pids (rootless Podman needs it); a vm's does not. It parses in dash and
// bash (nightly-F2).
func TestUserPidsCheck(t *testing.T) {
	c := Setup(Machine{User: "dev", Hostname: "h", Kind: InfoKindContainer})
	v := Setup(Machine{User: "dev", Hostname: "h", Kind: InfoKindVM, OwnKernel: true})
	if !strings.Contains(c, userPidsCheck) {
		t.Error("a container's Setup has no pids check")
	}
	if strings.Contains(v, userPidsCheck) {
		t.Error("a vm's Setup has the pids check")
	}
	for _, want := range []string{LingerDir + `/"$u"`, "Delegate=yes", `systemctl restart "user@$uid.service"`, "user@$uid.service/cgroup.controllers"} {
		if !strings.Contains(userPidsCheck, want) {
			t.Errorf("the pids check lacks %q", want)
		}
	}
	for _, sh := range []string{"dash", "bash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		if out, err := exec.Command(sh, "-n", "-c", c).CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v\n%s", sh, err, out)
		}
	}
}

// The pids check with stand-ins for systemd: it restarts the user's
// manager only when PID 1 gives user@ pids and a delegated scope lacks
// it, warns if that did not help or when PID 1 gives none (Podman sets
// its pids limit all the same: the start said nothing, podpids
// 2026-12-15), and does nothing without linger.
func TestUserPidsCheckRuns(t *testing.T) {
	sh, err := exec.LookPath("dash")
	if err != nil {
		sh = "sh"
	}
	for _, c := range []struct {
		name                 string
		linger               bool
		scope, after, userAt string
		restart              bool
		warn                 string
	}{
		{"fine", true, "cpu memory pids", "", "cpu memory pids", false, ""},
		{"stale manager", true, "cpu memory", "cpu memory pids", "cpu memory pids", true, ""},
		{"restart does not help", true, "cpu memory", "cpu memory", "cpu memory pids", true, "does not delegate the pids controller"},
		{"no pids from PID 1", true, "cpu memory", "", "cpu memory", false, "has no pids controller for the user"},
		{"no controllers at all", true, "", "", "", false, "has no pids controller for the user"},
		{"no linger", false, "cpu memory", "", "cpu memory pids", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bin, state, linger := filepath.Join(dir, "bin"), filepath.Join(dir, "state"), filepath.Join(dir, "linger")
			for _, d := range []string{bin, state, linger} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stubs := map[string]string{
				"podman":      "exit 0",
				"id":          "echo 1000",
				"runuser":     `while [ "$1" != -- ]; do shift; done; shift; exec "$@"`,
				"systemd-run": `cat "$STATE/scope"`,
				"systemctl":   `case "$*" in *is-active*) exit 0 ;; restart*) echo restart >> "$STATE/log"; cp "$STATE/after" "$STATE/scope" ;; esac`,
			}
			for name, body := range stubs {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for name, s := range map[string]string{"scope": c.scope, "after": c.after, "userat": c.userAt} {
				if err := os.WriteFile(filepath.Join(state, name), []byte(s+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.linger {
				if err := os.WriteFile(filepath.Join(linger, "dev"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(userPidsCheck, LingerDir, linger)
			script = strings.ReplaceAll(script, "/sys/fs/cgroup/user.slice/user-$uid.slice/user@$uid.service/cgroup.controllers", state+"/userat")
			cmd := exec.Command(sh, "-c", "set -e\nu=dev\n"+script)
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "STATE="+state)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			log, _ := os.ReadFile(filepath.Join(state, "log"))
			if restarted := strings.Contains(string(log), "restart"); restarted != c.restart {
				t.Errorf("restarted %v, want %v", restarted, c.restart)
			}
			if c.warn == "" && strings.Contains(string(out), WarnMarker) || !strings.Contains(string(out), c.warn) {
				t.Errorf("warning %q, want %q", out, c.warn)
			}
		})
	}
}
