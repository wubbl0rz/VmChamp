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
