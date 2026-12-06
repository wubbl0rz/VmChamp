package plan

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Setup gives the user sudo, or with NoSudo takes it away: no sudoers
// file, out of the root groups (sudo, docker; not users).
func TestSetupSudo(t *testing.T) {
	m := newSetupMachine(t)
	mc := Machine{User: "max", PubKey: "ssh-ed25519 AAAA", Hostname: "p"}
	m.run(mc)
	if got := m.read("sudoers.d/vmchamp"); got != "max ALL=(ALL) NOPASSWD:ALL\n" {
		t.Errorf("sudoers: %q", got)
	}
	if fi, err := os.Stat(filepath.Join(m.dir, "sudoers.d", "vmchamp")); err != nil || fi.Mode().Perm() != 0o440 {
		t.Errorf("sudoers mode: %v %v", fi, err)
	}
	if strings.Contains(m.read("log"), "gpasswd") {
		t.Error("with sudo, groups changed")
	}
	mc.NoSudo = true
	m.run(mc)
	for _, f := range []string{"sudoers.d/vmchamp"} {
		if got := m.read(f); got != "<missing>" {
			t.Errorf("%s stays without sudo: %q", f, got)
		}
	}
	log := m.read("log")
	for _, want := range []string{"gpasswd -d max sudo\n", "gpasswd -d max docker\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in:\n%s", want, log)
		}
	}
	if strings.Contains(log, "gpasswd -d max users") {
		t.Errorf("taken out of users:\n%s", log)
	}
}

// With NoSudo, Setup strips the setuid and setgid bits of every program
// but SetuidKeep's (the dbus helper, ssh-agent, utempter, newuidmap),
// also those a feature brings (fusermount3, chrome-sandbox), but not in
// rootless Podman's storage; the same at the next start; with sudo it
// gives them back.
func TestSetupSetuidOff(t *testing.T) {
	m := newSetupMachine(t)
	modes := map[string]os.FileMode{
		"usr/bin/sudo":        0o755 | os.ModeSetuid,
		"usr/bin/su":          0o755 | os.ModeSetuid,
		"usr/bin/chage":       0o755 | os.ModeSetgid,
		"usr/bin/unix_chkpwd": 0o755 | os.ModeSetuid | os.ModeSetgid,
		"usr/bin/newuidmap":   0o755 | os.ModeSetuid,
		"usr/bin/fusermount3": 0o755 | os.ModeSetuid,
		"usr/bin/tree":        0o755,
		"usr/bin/ssh-agent":   0o755 | os.ModeSetgid,
		"usr/lib/x86_64-linux-gnu/utempter/utempter": 0o755 | os.ModeSetgid,
		"usr/lib/dbus-1.0/dbus-daemon-launch-helper": 0o754 | os.ModeSetuid,
		"opt/google/chrome/chrome-sandbox":           0o755 | os.ModeSetuid,
		"var/lib/vmchamp-podman/max/storage/x/su":    0o755 | os.ModeSetuid,
		"usr/local/lib/fake/usr/bin/newuidmap":       0o755 | os.ModeSetuid,
	}
	kept := []string{"usr/bin/newuidmap", "usr/bin/ssh-agent", "usr/lib/x86_64-linux-gnu/utempter/utempter",
		"usr/lib/dbus-1.0/dbus-daemon-launch-helper", "var/lib/vmchamp-podman/max/storage/x/su"}
	for f, mode := range modes {
		p := filepath.Join(m.dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("sudo", filepath.Join(m.dir, "usr/bin/sudoedit")); err != nil {
		t.Fatal(err)
	}
	check := func(when string, off bool) {
		t.Helper()
		for f, mode := range modes {
			want := mode
			if off && !slices.Contains(kept, f) {
				want &^= os.ModeSetuid | os.ModeSetgid
			}
			if fi, err := os.Stat(filepath.Join(m.dir, f)); err != nil || fi.Mode() != want {
				t.Errorf("%s: %s is %v, want %v (%v)", when, f, fi, want, err)
			}
		}
	}
	mc := Machine{User: "max", PubKey: "ssh-ed25519 AAAA", Hostname: "p", NoSudo: true}
	m.run(mc)
	check("sudo no", true)
	rec := m.read("setuid-off")
	if n := strings.Count(rec, "\n"); n != 7 || !strings.Contains(rec, "6755 "+filepath.Join(m.dir, "usr/bin/unix_chkpwd")+"\n") ||
		!strings.Contains(rec, "4755 "+filepath.Join(m.dir, "opt/google/chrome/chrome-sandbox")+"\n") {
		t.Errorf("record:\n%s", rec)
	}
	m.run(mc)
	check("sudo no again", true)
	if got := m.read("setuid-off"); got != rec {
		t.Errorf("record changed:\n%s", got)
	}
	mc.NoSudo = false
	m.run(mc)
	check("sudo", false)
	if got := m.read("setuid-off"); got != "<missing>" {
		t.Errorf("record stays with sudo: %q", got)
	}
	m.run(mc)
	check("sudo again", false)
}

// vm-boot installs root's key from the kernel command line (vmchamp logs
// in as root with it).
func TestVMBootScriptRootKey(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	key, root := "ssh-ed25519 AAAA max@host", "ssh-ed25519 RRRR vmchamp root"
	b64 := base64.StdEncoding.EncodeToString
	s := cmdlineScript(t, dir, CmdlineKey+"="+b64([]byte(key))+" "+CmdlineRootKey+"="+b64([]byte(root)), VMBootScript("max"))
	s = strings.NewReplacer("/etc/", dir+"/etc/", "command -v ssh-keygen", "false").Replace(s)
	if out, err := exec.Command("sh", "-c", s).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for f, want := range map[string]string{"max": key + "\n", "root": root + "\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, "etc/ssh/authorized_keys", f)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", f, b, err)
		}
	}
}
