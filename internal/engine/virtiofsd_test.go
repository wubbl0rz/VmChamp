package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// usernsVerdict: no restriction, no probe; else virtiofsd's probe, else
// (status before the first start) the loaded profiles.
func TestUsernsVerdict(t *testing.T) {
	probed := 0
	probe := func(err error) func(string) error {
		return func(string) error { probed++; return err }
	}
	loaded := func(l, ok bool) func() (bool, bool) { return func() (bool, bool) { return l, ok } }
	on := func() bool { return true }
	off := func() bool { return false }
	for _, c := range []struct {
		name  string
		h     usernsHost
		want  UsernsCheck
		probe int
	}{
		{"free", usernsHost{restricted: off, virtiofsd: "/v", probe: probe(errors.New("x")), profileLoaded: loaded(false, true)}, UsernsCheck{State: UsernsFree}, 0},
		{"profile works", usernsHost{restricted: on, virtiofsd: "/v", probe: probe(nil), profileLoaded: loaded(false, true)}, UsernsCheck{State: UsernsAllowed}, 1},
		{"blocked", usernsHost{restricted: on, virtiofsd: "/v", probe: probe(errors.New("Error entering sandbox")), profileLoaded: loaded(true, true)},
			UsernsCheck{State: UsernsBlocked, Probe: "Error entering sandbox"}, 1},
		{"not extracted, loaded", usernsHost{restricted: on, probe: probe(nil), profileLoaded: loaded(true, true)}, UsernsCheck{State: UsernsAllowed}, 0},
		{"not extracted, none", usernsHost{restricted: on, probe: probe(nil), profileLoaded: loaded(false, true)}, UsernsCheck{State: UsernsBlocked}, 0},
		{"not extracted, unreadable", usernsHost{restricted: on, probe: probe(nil), profileLoaded: loaded(false, false)}, UsernsCheck{State: UsernsUnknown}, 0},
	} {
		probed = 0
		if got := usernsVerdict(c.h); got != c.want || probed != c.probe {
			t.Errorf("%s: %+v (%d probes), want %+v (%d)", c.name, got, probed, c.want, c.probe)
		}
	}
}

// The profile: the embedded virtiofsd's every version in the cache
// dir's real path (VMCHAMP_DIR, XDG_CACHE_HOME), else the binary's own
// real path; a path AppArmor would take for a pattern is refused.
func TestAppArmorProfile(t *testing.T) {
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	real := filepath.Join(tmp, "data", "vmchamp", "cache")
	os.MkdirAll(real, 0o700)
	os.Symlink(filepath.Join(tmp, "data"), filepath.Join(tmp, "link"))
	base := filepath.Join(tmp, "link", "vmchamp", "cache", "vmassets") // not there yet
	got, err := appArmorProfileFor(filepath.Join(base, "ecc8cb3bd78d", "virtiofsd"), base)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Lets vmchamp's virtiofsd make the user namespace of its sandbox,\n" +
		"# nothing else changes for it. Written by vmchamp.\n" +
		"abi <abi/4.0>,\n" +
		"include <tunables/global>\n" +
		"profile vmchamp-virtiofsd \"" + real + "/vmassets/*/virtiofsd\" flags=(unconfined) {\n" +
		"  userns,\n" +
		"}\n"
	if got != want {
		t.Errorf("embedded:\n%s\nwant:\n%s", got, want)
	}
	// A virtiofsd of its own (VMCHAMP_VIRTIOFSD, the host's).
	bin := filepath.Join(tmp, "data", "virtiofsd")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	os.Symlink(bin, filepath.Join(tmp, "vfs"))
	got, err = appArmorProfileFor(filepath.Join(tmp, "vfs"), base)
	if err != nil || !strings.Contains(got, "profile vmchamp-virtiofsd \""+bin+"\" flags=(unconfined) {\n  userns,\n}\n") {
		t.Errorf("own binary: %v\n%s", err, got)
	}
	for _, p := range []string{"/home/a*b/c", "/home/@{HOME}/c", "/home/x\"y", "/home/[ab]", "/home/x\\y", "/home/a\nb", "rel/x"} {
		if _, err := appArmorPath(p, "/*/virtiofsd"); err == nil || !strings.Contains(err.Error(), "set VMCHAMP_DIR") {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"/home/a b/.cache/vmchamp", "/srv/u+x/c=d,e:f@g~h"} {
		if got, err := appArmorPath(p, "/*/virtiofsd"); err != nil || got != p+"/*/virtiofsd" {
			t.Errorf("%q: %q %v", p, got, err)
		}
	}
	if _, err := appArmorProfileFor("", base); err == nil {
		t.Error("no virtiofsd: no error")
	}
}

// The status line's fix is one line (without the profile in the cache,
// what writes it); the error's has the one-liner on a line of its own.
func TestUsernsFix(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", "/v")
	if strings.Contains(UsernsFixLine(), "\n") || !strings.Contains(UsernsFixLine(), AppArmorStartWrites) || !strings.Contains(UsernsFixLine(), ConfineCommand) {
		t.Errorf("line: %q", UsernsFixLine())
	}
	if l := AppArmorInstallLine(); !strings.HasPrefix(l, "sudo cp /v/") || !strings.HasSuffix(l, "/vmchamp-virtiofsd.apparmor /etc/apparmor.d/vmchamp-virtiofsd && sudo apparmor_parser -r /etc/apparmor.d/vmchamp-virtiofsd") || strings.Contains(l, "vmchamp apparmor-profile") {
		t.Errorf("install line: %s", l)
	}
	for _, s := range []string{UsernsFix(), UsernsFixLine(), UsernsProblem(UsernsCheck{State: UsernsBlocked}), UsernsProblem(UsernsCheck{State: UsernsUnknown})} {
		if strings.Contains(strings.ToLower(s), "human") {
			t.Errorf("%q", s)
		}
	}
}

// A confined virtiofsd: no sandbox of its own, the socket and the dir by
// fds, files only in the dir (read only for a read-only share).
func TestVirtiofsdConfineArgs(t *testing.T) {
	got := strings.Join(virtiofsdConfineArgs(VMShare{Tag: "vol0", Dir: "/src", Pin: true}, "/c/virtiofsd"), " ")
	want := "internal confine --no-connect --need-landlock --rw /proc/self/fd/4 --ro /proc/sys/fs/nr_open -- /c/virtiofsd " +
		"--fd=3 --shared-dir=/proc/self/fd/4 --sandbox=none --inode-file-handles=never"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	got = strings.Join(virtiofsdConfineArgs(VMShare{Tag: "vmchamp", Dir: "/c/guestbin/ab", ReadOnly: true}, "/c/virtiofsd"), " ")
	want = "internal confine --no-connect --need-landlock --ro /proc/self/fd/4 --ro /proc/sys/fs/nr_open -- /c/virtiofsd " +
		"--fd=3 --shared-dir=/proc/self/fd/4 --sandbox=none --inode-file-handles=never --readonly"
	if got != want {
		t.Errorf("read-only:\ngot  %s\nwant %s", got, want)
	}
}
