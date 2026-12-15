package runcfg

// Setups that are gone: another setup (VMCHAMP_DIR, XDG_CONFIG_HOME)
// leaves its subdir of SSHDir and its Include line in ~/.ssh/config when
// its config dir is deleted. self status lists them, self repair takes
// them out (StaleSetups, RemoveStaleSetup).

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A StaleSetup is another setup's subdir of SSHDir, or its Include line,
// whose setup is gone: the config dir its mark names does not exist any
// more, or the subdir itself is gone and only the Include line is left.
type StaleSetup struct {
	Dir       string   // setup-<hash> in SSHDir; it may be gone
	ConfigDir string   // its mark's; "" when Dir is gone
	Include   string   // its Include line
	Included  bool     // ~/.ssh/config has that line
	Entries   []string // its machines' names (NAME.conf in Dir)
}

// StaleSetups are home's setups other than current whose setup is gone:
// a subdir whose mark names a config dir that gone tells is gone (the
// caller's look: a drive not mounted is not gone), or an Include line of
// a setup subdir that is not there. A subdir without a mark, or whose
// mark does not name the setup of its hash, is not vmchamp's to judge
// and never stale; so is the default setup.
func StaleSetups(home string, current Setup, gone func(configDir string) bool) []StaleSetup {
	subs := map[string]bool{} // setup-<hash> -> ~/.ssh/config includes it
	if ents, err := os.ReadDir(SSHDir(home)); err == nil {
		for _, e := range ents {
			if isSetupSub(e.Name()) {
				subs[e.Name()] = false
			}
		}
	}
	if b, err := os.ReadFile(sshConfigPath(home)); err == nil {
		for line := range strings.Lines(string(b)) {
			if sub, ok := includeSetup(home, line); ok && sub != "" {
				subs[sub] = true
			}
		}
	}
	var out []StaleSetup
	for sub, included := range subs {
		dir := filepath.Join(SSHDir(home), sub)
		if current.Own && dir == current.Dir {
			continue
		}
		if s, ok := staleSetup(home, dir, gone); ok {
			s.Included = included
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b StaleSetup) int { return strings.Compare(a.Dir, b.Dir) })
	return out
}

// isSetupSub tells whether name is the name of another setup's subdir of
// SSHDir: setup- and 12 hex digits.
func isSetupSub(name string) bool {
	hash, ok := strings.CutPrefix(name, setupPrefix)
	return ok && len(hash) == 12 && strings.Trim(hash, "0123456789abcdef") == ""
}

// staleSetup is the StaleSetup of the setup subdir dir if it is stale
// (StaleSetups), without Included.
func staleSetup(home, dir string, gone func(string) bool) (StaleSetup, bool) {
	s := StaleSetup{Dir: dir, Include: "Include ~/.ssh/vmchamp/" + filepath.Base(dir) + "/*.conf"}
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s, true
	}
	if err != nil || !fi.IsDir() {
		return s, false // a link or a file: not vmchamp's
	}
	b, err := os.ReadFile(filepath.Join(dir, setupMark))
	cfg := strings.TrimSpace(string(b))
	if err != nil || !filepath.IsAbs(cfg) || SetupOf(home, cfg).Dir != dir || !gone(cfg) {
		return s, false
	}
	s.ConfigDir = cfg
	confs, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	for _, c := range confs {
		s.Entries = append(s.Entries, strings.TrimSuffix(filepath.Base(c), ".conf"))
	}
	return s, true
}

// RemoveStaleSetup takes the stale setup s out of home: its Include line
// (and the comment EnsureInclude put above it; every other line of
// ~/.ssh/config stays) and its subdir. Right before, under the lock on
// ~/.ssh, it looks again whether s is still stale (gone as for
// StaleSetups): a setup that came back meanwhile keeps both. removed
// tells whether anything went.
func RemoveStaleSetup(home string, s StaleSetup, gone func(string) bool) (removed bool, err error) {
	still := func() bool {
		_, ok := staleSetup(home, s.Dir, gone)
		return ok
	}
	removed, err = removeIncludeIf(home, s.Include, still)
	if err != nil || !still() {
		return removed, err
	}
	if fi, err := os.Lstat(s.Dir); err == nil && fi.IsDir() {
		if err := os.RemoveAll(s.Dir); err != nil {
			return removed, err
		}
		removed = true
	}
	return removed, nil
}
