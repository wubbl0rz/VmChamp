package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kvmRun runs kvmSetup(nested) for user max with its commands faked:
// group kvm there or not, max's groups, /dev/kvm's mode ("" no device),
// a udev rule for kvm in the distro's rules or not. It returns the log
// of what changed and the dir.
func kvmRun(t *testing.T, nested, group bool, groups, mode string, udevRule bool) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	bin, log := filepath.Join(dir, "bin"), filepath.Join(dir, "log")
	getent := "exit 2"
	if group {
		getent = "echo kvm:x:993:"
	}
	for name, s := range map[string]string{
		"getent":   getent,
		"groupadd": `echo "groupadd $*" >> ` + log,
		"gpasswd":  `echo "gpasswd $*" >> ` + log,
		"chown":    `echo "chown $*" >> ` + log,
		"chmod":    `echo "chmod $*" >> ` + log,
		"id":       `echo "` + groups + `"`,
		"stat":     `echo ` + mode,
	} {
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+s+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	lib := filepath.Join(dir, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	rules := `SUBSYSTEM=="misc", KERNEL=="fuse", MODE="0666"` + "\n"
	if udevRule {
		rules += `KERNEL=="kvm", GROUP="kvm", MODE="0666", OPTIONS+="static_node=kvm"` + "\n"
	}
	if err := os.WriteFile(filepath.Join(lib, "50-udev-default.rules"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	if mode != "" {
		if err := os.WriteFile(filepath.Join(dir, "kvm"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := "set -e\nu=max\n" + strings.Join(kvmSetup(nested), "\n") + "\n"
	for _, r := range [][2]string{
		// A file stands for the device.
		{"[ -c " + kvmDev + " ]", "[ -e " + kvmDev + " ]"},
		{kvmDev, filepath.Join(dir, "kvm")},
		{kvmUdevRule, filepath.Join(dir, "etc/rules.d/65-vmchamp-kvm.rules")},
		{kvmUdevDirs[0] + "/", lib + "/"},
		{kvmUdevDirs[1] + "/", filepath.Join(dir, "none") + "/"},
		{kvmUdevDirs[2] + "/", filepath.Join(dir, "etc/rules.d") + "/"},
		{"mkdir -p /etc/udev/rules.d", "mkdir -p " + filepath.Join(dir, "etc/rules.d")},
	} {
		if nested && !strings.Contains(s, r[0]) {
			t.Fatalf("kvmSetup has no %q:\n%s", r[0], s)
		}
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	cmd := exec.Command("sh", "-c", s)
	cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		t.Fatalf("kvm setup: %v %s\n%s", err, out, s)
	}
	b, _ := os.ReadFile(log)
	return string(b), dir
}

// With nested the user gets into group kvm, made if missing, and
// /dev/kvm is root:kvm 0660 unless all may use it.
func TestKVMSetupNested(t *testing.T) {
	log, dir := kvmRun(t, true, false, "max users", "600", true)
	for _, want := range []string{"groupadd -r kvm\n", "chown root:kvm " + filepath.Join(dir, "kvm") + "\n", "chmod 0660 " + filepath.Join(dir, "kvm") + "\n", "gpasswd -a max kvm\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in:\n%s", want, log)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "etc/rules.d/65-vmchamp-kvm.rules")); err == nil {
		t.Error("a udev rule where the distro has one")
	}

	// Group there, the user in it, a distro's 0666: nothing to do.
	if log, _ := kvmRun(t, true, true, "max users kvm", "666", true); log != "" {
		t.Errorf("changed:\n%s", log)
	}
	// No device (the host's nested off): only the group.
	if log, _ := kvmRun(t, true, true, "max", "", true); log != "gpasswd -a max kvm\n" {
		t.Errorf("without /dev/kvm:\n%s", log)
	}
}

// No udev rule for kvm in the distro's: vmchamp's.
func TestKVMSetupUdevRule(t *testing.T) {
	_, dir := kvmRun(t, true, true, "max kvm", "660", false)
	b, err := os.ReadFile(filepath.Join(dir, "etc/rules.d/65-vmchamp-kvm.rules"))
	if err != nil || string(b) != `KERNEL=="kvm", GROUP="kvm", MODE="0660"`+"\n" {
		t.Errorf("rule: %q %v", b, err)
	}
}

// Without nested the user leaves group kvm (the base put it in), and
// nothing else changes; not in it, nothing at all.
func TestKVMSetupNotNested(t *testing.T) {
	if log, _ := kvmRun(t, false, true, "max users kvm", "660", true); log != "gpasswd -d max kvm\n" {
		t.Errorf("got:\n%s", log)
	}
	if log, _ := kvmRun(t, false, true, "max users kvmx", "660", true); log != "" {
		t.Errorf("got:\n%s", log)
	}
}

// Setup does it in a vm only, and records nested for vmchamp-info.
func TestSetupKVMOnlyVM(t *testing.T) {
	mc := Machine{User: "max", PubKey: "ssh-ed25519 AAAA", Hostname: "p", Kind: InfoKindVM, OwnKernel: true, CanNest: true, Nested: true}
	s := Setup(mc)
	if !strings.Contains(s, `gpasswd -a "$u" kvm`) || !strings.Contains(s, "'nested=yes'") {
		t.Errorf("vm with nested:\n%s", s)
	}
	mc.Nested = false
	if s := Setup(mc); !strings.Contains(s, `gpasswd -d "$u" kvm`) || !strings.Contains(s, "'nested=no'") {
		t.Errorf("vm without nested:\n%s", s)
	}
	mc.Kind, mc.OwnKernel, mc.CanNest, mc.Nested = InfoKindContainer, false, false, false
	if s := Setup(mc); strings.Contains(s, "kvm") || strings.Contains(s, "nested=") {
		t.Errorf("container:\n%s", s)
	}
}
