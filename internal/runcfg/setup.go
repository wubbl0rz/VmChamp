package runcfg

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// A Setup is where one vmchamp setup (its config dir: the default one, or
// one VMCHAMP_DIR or XDG_CONFIG_HOME moves) keeps its ssh entries, and the
// Include line of ~/.ssh/config that picks them up. Every setup of a user
// shares ~/.ssh/vmchamp (and its key); the default setup's entries are at
// its top, another setup's in a subdir of its own, so no setup takes
// another's entries for its own (rm, self repair, self uninstall) and
// none overwrites another's entry of a machine of the same name.
//
// Its machines' ssh aliases carry its ID (Alias), so no two setups'
// machines share one: ssh NAME.vmchamp is the default setup's NAME,
// ssh NAME.ID.vmchamp another setup's.
type Setup struct {
	Dir     string // the entries: NAME.conf and NAME.known_hosts
	Include string // the line of ~/.ssh/config for them
	Own     bool   // Dir is a subdir of SSHDir: not the default setup
	// ID is in its machines' aliases: "" for the default setup, else
	// the first idLen hex digits of its subdir's hash.
	ID string
}

// idLen is the length of a Setup's ID: 4 hex digits keep the alias
// short. Two setups of one user with the same ID (1 in 65536 for a
// pair) and a machine of the same name would share its aliases again:
// openReach refuses vmchamp-open then (ReachedBy), vmchamp's own ssh
// takes the machine's own entry (-F) as always.
const idLen = 4

// Alias, OpenAlias and RootAlias are the ssh aliases of s's machine name.
func (s Setup) Alias(name string) string     { return Alias(s.ID, name) }
func (s Setup) OpenAlias(name string) string { return OpenAlias(s.ID, name) }
func (s Setup) RootAlias(name string) string { return RootAlias(s.ID, name) }

// setupPrefix starts the name of another setup's subdir of SSHDir.
const setupPrefix = "setup-"

// setupMark is the file in such a subdir naming its setup's config dir,
// for whoever looks.
const setupMark = "setup"

// SetupOf is the Setup of the config dir configDir (project.ConfigDir)
// for home. "" is the default one.
func SetupOf(home, configDir string) Setup {
	if configDir == "" || filepath.Clean(configDir) == filepath.Join(home, ".config", "vmchamp") {
		return Setup{Dir: SSHDir(home), Include: IncludeLine}
	}
	sum := sha256.Sum256([]byte(filepath.Clean(configDir)))
	hash := hex.EncodeToString(sum[:6])
	sub := setupPrefix + hash
	return Setup{
		Dir:     filepath.Join(SSHDir(home), sub),
		Include: "Include ~/.ssh/vmchamp/" + sub + "/*.conf",
		Own:     true,
		ID:      hash[:idLen],
	}
}

// idOf is the Setup.ID of the setup whose entries are in the subdir sub
// of SSHDir (includeSetup's).
func idOf(sub string) string {
	if sub == "" {
		return ""
	}
	return strings.TrimPrefix(sub, setupPrefix)[:idLen]
}

// MkDir makes s.Dir (0700); another setup's subdir gets its mark naming
// configDir.
func (s Setup) MkDir(configDir string) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if !s.Own {
		return nil
	}
	mark := filepath.Join(s.Dir, setupMark)
	if b, err := os.ReadFile(mark); err == nil && strings.TrimSpace(string(b)) == filepath.Clean(configDir) {
		return nil
	}
	return fsutil.WriteFile(mark, []byte(filepath.Clean(configDir)+"\n"), 0o600)
}

// OtherSetups are the subdirs of home's SSHDir of setups other than s,
// each named by its mark (the config dir), else by the subdir.
func OtherSetups(home string, s Setup) []string {
	ents, err := os.ReadDir(SSHDir(home))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		p := filepath.Join(SSHDir(home), e.Name())
		if !e.IsDir() || !strings.HasPrefix(e.Name(), setupPrefix) || p == s.Dir {
			continue
		}
		out = append(out, setupName(p))
	}
	return out
}

// setupName is another setup's subdir dir named by its mark (the config
// dir), else by itself.
func setupName(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, setupMark)); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	return dir
}

// Reached is the setup whose entry s's alias of NAME reaches when that is
// not s's: only a setup with the same ID has the same alias (idLen), and
// ssh takes the first entry of a host, so it is the setup whose Include
// line comes first in home's ~/.ssh/config among those with s's ID and
// an entry NAME. Other is false when it is s's (or none's); ConfigDir
// names the other one.
type Reached struct {
	Other     bool
	ConfigDir string
}

// ReachedBy is the Reached of project name for setup s.
func ReachedBy(home string, s Setup, name string) Reached {
	b, err := os.ReadFile(sshConfigPath(home))
	if err != nil {
		return Reached{}
	}
	for line := range strings.Lines(string(b)) {
		sub, ok := includeSetup(line)
		if !ok || idOf(sub) != s.ID {
			continue
		}
		dir := filepath.Join(SSHDir(home), sub)
		if _, err := os.Stat(filepath.Join(dir, name+".conf")); err != nil {
			continue
		}
		if dir == s.Dir {
			return Reached{}
		}
		return Reached{Other: true, ConfigDir: setupName(dir)}
	}
	return Reached{}
}

// KeyOnlyFor tells whether vmchamp's key is all of home's SSHDir that is
// left once another setup s takes its subdir away: no entries of the
// default setup, no other setup's subdir, and no default Include in
// ~/.ssh/config (the default setup adds it at its first start). Then
// that setup's uninstall takes the key too.
func KeyOnlyFor(home string, s Setup) bool {
	if !s.Own {
		return false
	}
	ents, err := os.ReadDir(SSHDir(home))
	if err != nil {
		return false
	}
	for _, e := range ents {
		switch e.Name() {
		case "id_ed25519", "id_ed25519.pub", "key.lock", filepath.Base(s.Dir):
		default:
			return false
		}
	}
	state, err := CheckInclude(home, IncludeLine)
	return err == nil && state == IncludeMissing
}

// IsSetupMark tells whether name (in a setup's Dir) is its mark.
func IsSetupMark(name string) bool { return name == setupMark }
