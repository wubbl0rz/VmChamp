package runcfg

import (
	"os"
	"path/filepath"
	"testing"
)

// An Include of the vmchamp dir below another home (a backup, another
// user) is the user's own line: it is no setup of this home, so it is
// never stale, and self repair and self uninstall keep it byte for byte.
func TestIncludeOfAnotherHomeKept(t *testing.T) {
	home := t.TempDir()
	path := sshConfigPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const sub = "setup-0123456789ab"
	mine := "Include /mnt/backup/olduser/.ssh/vmchamp/" + sub + "/*.conf\nInclude /mnt/backup/olduser/.ssh/vmchamp/*.conf\nHost x\n  User y\n"
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cur := SetupOf(home, filepath.Join(t.TempDir(), "config"))
	if s := StaleSetups(home, cur, gone); len(s) != 0 {
		t.Errorf("stale: %+v", s)
	}
	// As self repair would call it for that line read as this home's.
	stale := StaleSetup{Dir: filepath.Join(SSHDir(home), sub), Include: "Include ~/.ssh/vmchamp/" + sub + "/*.conf", Included: true}
	if removed, err := RemoveStaleSetup(home, stale, gone); err != nil || removed || read() != mine {
		t.Errorf("self repair: removed %v, %v, the config:\n%s", removed, err, read())
	}
	if removed, err := RemoveInclude(home, IncludeLine); err != nil || removed || read() != mine {
		t.Errorf("self uninstall: removed %v, %v, the config:\n%s", removed, err, read())
	}
	// The line of this home is missing, and added above the user's lines.
	if s, err := FixInclude(home, IncludeLine); err != nil || s != IncludeMissing {
		t.Errorf("fix: %v %v", s, err)
	}
	if want := includeComment + "\n" + IncludeLine + "\n\n" + mine; read() != want {
		t.Errorf("after the fix:\n%s\nwant:\n%s", read(), want)
	}
	// This home written out still counts.
	own := "Include " + home + "/.ssh/vmchamp/*.conf\n"
	if IncludeOf(home, own, IncludeLine) != IncludeTop || IncludeOf(home, mine, IncludeLine) != IncludeMissing {
		t.Error("the Include of this home, written out, does not count")
	}
}
