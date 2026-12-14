package check

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// SetupGone tells whether another vmchamp setup, named by its config
// dir, is gone for sure: the dir above the config dir (VMCHAMP_DIR,
// which holds the vm machines' disks too; XDG_CONFIG_HOME) is not
// there, and nothing says it may only look gone (MayOnlyLookGone: a
// drive not mounted). A setup with only its config dir deleted may
// still have machines: not gone.
func SetupGone(configDir string) bool {
	root := filepath.Dir(filepath.Clean(configDir))
	_, err := os.Stat(root)
	return errors.Is(err, fs.ErrNotExist) && MayOnlyLookGone(root) == ""
}

// StaleSSHSetups are the ssh entries dirs and Include lines in home of
// other vmchamp setups that are gone (runcfg.StaleSetups): self repair
// removes them.
func StaleSSHSetups(home string) []runcfg.StaleSetup {
	if home == "" {
		return nil
	}
	cfg, _ := project.ConfigDir()
	return runcfg.StaleSetups(home, runcfg.SetupOf(home, cfg), SetupGone)
}

// staleSetupLeftovers are StaleSSHSetups as leftovers (kind "ssh setup",
// RepairKinds) for the report; self repair removes them with
// runcfg.RemoveStaleSetup, not by paths.
func staleSetupLeftovers(home string) []Leftover {
	var ls []Leftover
	for _, s := range StaleSSHSetups(home) {
		ls = append(ls, Leftover{Item: Item{Status: Info, Show: true, Label: "ssh setup " + tilde(home, s.Dir), Detail: StaleSetupText(home, s)}, Kind: "ssh setup"})
	}
	return ls
}

// StaleSetupText says why s is stale and what of it is left.
func StaleSetupText(home string, s runcfg.StaleSetup) string {
	if s.ConfigDir == "" {
		return "an Include line in ~/.ssh/config for " + tilde(home, s.Dir) + ", which is gone"
	}
	entries := "no ssh entries"
	if n := len(s.Entries); n > 0 {
		entries = plural(n, "ssh entry")
	}
	t := "its setup " + tilde(home, s.ConfigDir) + " is gone: " + entries
	if s.Included {
		t += ", its Include line in ~/.ssh/config"
	}
	return t
}
