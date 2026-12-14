package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// Another setup's ssh entries are no leftovers: self repair under
// VMCHAMP_DIR offered to remove the default setup's entry of a real
// project ("ssh entry kekw"; --yes removed it), as every setup shared
// ~/.ssh/vmchamp. Now a setup sees only its own entries dir.
func TestLeftoversOtherSetupsSSH(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("VMCHAMP_DIR", root)
	for _, d := range []string{"config/projects", "cache/projects", "data/home"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	// The default setup's entry of its project kekw, and its key.
	def := runcfg.SSHDir(home)
	writeSized(t, filepath.Join(def, "kekw.conf"), 10)
	writeSized(t, filepath.Join(def, "id_ed25519"), 10)
	// This setup's own entry of a machine gone: a leftover.
	own := runcfg.SetupOf(home, filepath.Join(root, "config"))
	if !own.Own {
		t.Fatal("a VMCHAMP_DIR setup is not the default one")
	}
	writeSized(t, filepath.Join(own.Dir, "gone.conf"), 10)

	items := FindLeftovers(&Env{Home: home}, false)
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
		for _, p := range it.Paths {
			if filepath.Dir(p) == def {
				t.Errorf("another setup's file is a leftover: %s (%s)", p, it.Label)
			}
		}
	}
	found := false
	for _, it := range items {
		for _, p := range it.Paths {
			if p == filepath.Join(own.Dir, "gone.conf") {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("this setup's own stale entry not found: %q", labels)
	}
}

// Another setup that is gone (its config dir deleted) shows in the
// report as a leftover for self repair, but never in FindLeftovers: rm
// --leftovers would remove its subdir and leave its Include line.
func TestLeftoversStaleSetup(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("VMCHAMP_DIR", root)
	// Its VMCHAMP_DIR is gone; the dir above has more in it (an empty
	// one may be a mount point without its drive: not gone for sure).
	parent := t.TempDir()
	writeSized(t, filepath.Join(parent, "other"), 1)
	goneCfg := filepath.Join(parent, "vmchamp", "config")
	s := runcfg.SetupOf(home, goneCfg)
	if err := s.MkDir(goneCfg); err != nil {
		t.Fatal(err)
	}
	writeSized(t, filepath.Join(s.Dir, "a.conf"), 10)
	writeSized(t, filepath.Join(s.Dir, "b.conf"), 10)
	if _, err := runcfg.EnsureInclude(home, s.Include); err != nil {
		t.Fatal(err)
	}
	for _, l := range FindLeftovers(&Env{Home: home}, false) {
		if l.Kind == "ssh setup" {
			t.Errorf("rm --leftovers would take %+v", l)
		}
	}
	sec := Leftovers(&Env{Home: home})
	if len(sec.Items) != 1 || sec.Items[0].Detail != "1 ssh setup" || !sec.Items[0].Show || sec.Items[0].Hint != "vmchamp self repair · removes them" {
		t.Errorf("items %+v", sec.Items)
	}
	st := StaleSSHSetups(home)
	if len(st) != 1 {
		t.Fatalf("stale %+v", st)
	}
	// Its VMCHAMP_DIR back with only the config dir missing: its vm
	// machines' disks may be there, it is no leftover.
	if err := os.MkdirAll(filepath.Join(parent, "vmchamp", "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if st := StaleSSHSetups(home); len(st) != 0 {
		t.Errorf("config dir gone, VMCHAMP_DIR there: stale %+v", st)
	}
	os.RemoveAll(filepath.Join(parent, "vmchamp"))
	want := "its setup " + goneCfg + " is gone: 2 ssh entries, its Include line in ~/.ssh/config"
	if got := StaleSetupText(home, st[0]); got != want {
		t.Errorf("text %q, want %q", got, want)
	}
}
