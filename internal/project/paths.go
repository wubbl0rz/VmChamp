package project

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// key names the project's files on the host: the directory name plus a
// hash of Dir, so same-named directories stay apart and a renamed machine
// keeps its files. A scratch machine (no Dir) uses its name.
func (p *Project) key() string {
	base := p.Name
	if p.Dir != "" {
		base = Sanitize(filepath.Base(p.Dir), "project")
	}
	sum := sha256.Sum256([]byte(p.Dir))
	return base + "-" + hex.EncodeToString(sum[:4])
}

// HomeDir is the persistent home on the host: home/<key> in DataDir, not
// the cache dir, as it holds the user's files.
func (p *Project) HomeDir() (string, error) {
	if p.IsLogin() {
		return dataPath(loginDir, "home")
	}
	return dataPath("home", p.key())
}

// NixDiskExt ends the name of the disk that holds the Nix store of a home
// (feature nix) for a vm on a Mac: HomeDir + NixDiskExt, beside the home,
// where the machine cannot replace it. It belongs to the home.
const NixDiskExt = ".nix.qcow2"

// NixVolumeExt ends the name of the note which volume of which engine holds
// the Nix store of a home for a container machine on a Mac.
const NixVolumeExt = ".nix.volume"

// NixVolumeFile is the project's file of that kind.
func (p *Project) NixVolumeFile() (string, error) {
	dir, err := p.HomeDir()
	if err != nil {
		return "", err
	}
	return dir + NixVolumeExt, nil
}

// NixDiskFile is the project's file of that kind.
func (p *Project) NixDiskFile() (string, error) {
	dir, err := p.HomeDir()
	if err != nil {
		return "", err
	}
	return dir + NixDiskExt, nil
}

// loginDir holds the login machine's files (IsLogin) in DataDir: in
// AuthDir, not among the projects', so nothing that lists projects,
// homes or leftovers sees it. Its cache files go to CacheDir/auth.
var loginDir = filepath.Join("auth", "machine")

// configFile is the project's file with suffix ext beside SettingsFile:
// in ConfigDir/projects, the login machine's in loginDir.
func (p *Project) configFile(ext string) (string, error) {
	if p.IsLogin() {
		return dataPath(loginDir, p.key()+ext)
	}
	return configPath("projects", p.key()+ext)
}

// LoginFile is the login machine's file name in its own dir (loginDir):
// its ssh entry and known hosts.
func LoginFile(name string) (string, error) { return dataPath(loginDir, name) }

// SettingsFile holds what vmchamp setup asked: projects/<key>.toml in
// ConfigDir. Not in the project: the answers fit this host and user.
func (p *Project) SettingsFile() (string, error) {
	return p.configFile(SettingsExt)
}

// SettingsExt is the extension of a SettingsFile.
const SettingsExt = ".toml"

// ConfigFile is vmchamp's global settings (package config).
func ConfigFile() (string, error) {
	return configPath("config.toml")
}

// FeaturesDir holds the user's own features, <name>.toml each
// (guest.ParseFeature), for every project.
func FeaturesDir() (string, error) {
	return configPath("features")
}

// TemplatesDir holds the user's own setup templates, <name>.toml each
// (settings.ParseTemplate).
func TemplatesDir() (string, error) {
	return configPath("templates")
}

// GroupsFile is the user's global groups of network rules
// (egress.GlobalSource), usable by every project's rules.
func GroupsFile() (string, error) {
	return configPath("groups")
}

// GroupsFileOfRules and FeaturesDirOfRules are GroupsFile and
// FeaturesDir beside the RulesFile rulesPath: for netd, which knows
// only the rules file.
func GroupsFileOfRules(rulesPath string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(rulesPath)), "groups")
}

func FeaturesDirOfRules(rulesPath string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(rulesPath)), "features")
}

// RulesFile is the network rules of network mode filtered: <key>.rules
// next to SettingsFile. What reads or writes it takes SafeRulesFile.
func (p *Project) RulesFile() (string, error) {
	return p.configFile(".rules")
}

// CustomFile is the project's custom setup (package custom):
// <key>.custom.sh beside SettingsFile, scratch machines' too; vmchamp
// setup writes it. What reads it takes SafeCustomFile.
func (p *Project) CustomFile() (string, error) {
	return p.configFile(".custom.sh")
}

// SafeCustomFile is CustomFile, an error if it is looked up through the
// project directory or the home on the host, where the machine writes:
// run_layer runs as root, and the machine must not choose what.
func (p *Project) SafeCustomFile() (string, error) {
	path, err := p.CustomFile()
	if err != nil {
		return "", err
	}
	if err := p.notInMachine("custom setup", path); err != nil {
		return "", err
	}
	return path, nil
}

// CustomLogFile is the output of the project's custom setup, its layer
// build and run_user's runs (vmchamp logs --custom), in CacheDir.
func (p *Project) CustomLogFile() (string, error) { return p.cacheFile(".custom.log") }

// CustomStateFile is how run_user's last run at a start went, "HASH
// done" or "HASH failed" (for status), in CacheDir.
func (p *Project) CustomStateFile() (string, error) { return p.cacheFile(".custom.state") }

// SettingsOfRules is the SettingsFile beside the RulesFile rulesPath:
// for netd, which knows only the rules file.
func SettingsOfRules(rulesPath string) string {
	return strings.TrimSuffix(rulesPath, ".rules") + SettingsExt
}

// BlockedFile is netd's record of what network mode filtered refused
// (blocks.Path of RulesFile).
func (p *Project) BlockedFile() (string, error) {
	return p.configFile(".blocked")
}

// AskFile is what the machine asked for (vmchamp-info filter ask) and
// what the user decided (asks.File).
func (p *Project) AskFile() (string, error) {
	return p.configFile(".ask")
}

// GitSeenFile records what in the project's .git runs programs on the
// host (hostgit.Seen) as start last saw it, so start and status warn of
// what is new.
func (p *Project) GitSeenFile() (string, error) {
	return p.configFile(".githooks")
}

// MountsFile records the real path of each of the project's extra
// mounts as it was added or first mounted (mounts.Reals).
func (p *Project) MountsFile() (string, error) {
	return p.configFile(".mounts.json")
}

// GlobalMountsFile is MountsFile of every machine's mounts (vmchamp's
// config).
func GlobalMountsFile() (string, error) {
	return configPath("mounts.json")
}

// SafeRulesFile is RulesFile, an error if resolving it looks up any entry
// (the file, a dir on the way, a symlink's target) in the project dir or
// HomeDir: the machine writes there and must not widen its own rules.
// CheckPlace checks this and more at each start.
func (p *Project) SafeRulesFile() (string, error) {
	path, err := p.RulesFile()
	if err != nil {
		return "", err
	}
	if err := p.notInMachine("rules", path); err != nil {
		return "", err
	}
	return path, nil
}

// notInMachine is an error if path (what, for it) is looked up through
// a directory entry in the project directory or its home on the host
// (lookedUpIn).
func (p *Project) notInMachine(what, path string) error {
	var roots []string
	if p.Dir != "" {
		roots = append(roots, p.Dir)
	}
	if home, err := p.HomeDir(); err == nil {
		roots = append(roots, home)
	}
	entry, root, err := lookedUpIn(path, roots)
	if err != nil {
		return fmt.Errorf("%s %s: %w", what, path, err)
	}
	if entry != "" {
		return fmt.Errorf("%s %s lie in %s, where the machine writes: refused, move them out", what, path, root)
	}
	return nil
}

// resolve is path with its symlinks followed, dangling ones included;
// missing parts are kept as they are. depth counts the symlinks followed.
func resolve(path string, depth int) (string, error) {
	if depth > 40 {
		return "", errors.New("too many symlinks")
	}
	r, err := filepath.EvalSymlinks(path)
	if err == nil {
		return r, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
		to, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(path), to)
		}
		return resolve(to, depth+1)
	}
	dir := filepath.Dir(path)
	if dir == path {
		return path, nil
	}
	d, err := resolve(dir, depth)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, filepath.Base(path)), nil
}

// within tells whether path is root or lies under it; both clean.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, "../"))
}

// BuildLogFile holds the output of the project's last base image build.
func (p *Project) BuildLogFile() (string, error) { return p.cacheFile(".build.log") }

// BridgeLockFile is the vmchamp-open bridge's lock, holding its PID.
func (p *Project) BridgeLockFile() (string, error) { return p.cacheFile(".bridge.lock") }

// MachineLockFile is the flock start, stop, rm and the bridge take so they
// never start or stop the machine at once.
func (p *Project) MachineLockFile() (string, error) { return p.cacheFile(".machine.lock") }

// DevicesFile is where the bridge says which of the setting devices the
// running machine has (vmchamp status).
func (p *Project) DevicesFile() (string, error) { return p.cacheFile(".devices") }

// SSHFSFile records the machine's open sshfs mounts (vmchamp mounts
// open), so mounts, status, stop and rm see them.
func (p *Project) SSHFSFile() (string, error) { return p.cacheFile(SSHFSExt) }

// SSHFSExt ends every SSHFSFile.
const SSHFSExt = ".sshfs.json"

// BridgeLogFile is the vmchamp-open bridge's log.
func (p *Project) BridgeLogFile() (string, error) { return p.cacheFile(".bridge.log") }

// cacheFile is the project's file with suffix ext in the cache dir.
func (p *Project) cacheFile(ext string) (string, error) {
	if p.IsLogin() {
		return under(CacheDir, []string{"auth", p.key() + ext})
	}
	dir, err := ProjectsCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, p.key()+ext), nil
}

// configPath is elem in ConfigDir.
func configPath(elem ...string) (string, error) { return under(ConfigDir, elem) }

// dataPath is elem in DataDir.
func dataPath(elem ...string) (string, error) { return under(DataDir, elem) }

func under(dir func() (string, error), elem []string) (string, error) {
	d, err := dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{d}, elem...)...), nil
}

// RemoveHome removes a home dir (or HomesDir) entirely. Read-only dirs
// (Go's module cache) defeat os.RemoveAll, so on failure it makes them
// writable and retries.
//
// The machine writes in a home, so nothing here follows a symlink:
// RemoveAll and WalkDir don't, and chmodDir uses O_NOFOLLOW in case a dir
// was swapped for a link after the walk saw it.
func RemoveHome(dir string) error {
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr == nil && d.IsDir() {
			if info, ierr := d.Info(); ierr == nil && info.Mode().Perm()&0o700 != 0o700 {
				chmodDir(path, info.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// chmodDir chmods directory path via an O_NOFOLLOW descriptor (not
// os.Chmod, which follows a symlink); a symlink is an error.
func chmodDir(path string, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(mode)
}

// Key is what names the project's files on the host (see key), for
// vmchamp status to match files to projects.
func (p *Project) Key() string { return p.key() }

// HomesDir holds the homes kept on the host, one per HomeDir.
func HomesDir() (string, error) { return dataPath("home") }

// ForkDir holds vmchamp fork's receive journals: the temp dirs each
// made, for the next receive to remove if it broke off.
func ForkDir() (string, error) { return dataPath("fork") }

// KeysDir holds vmchamp's root key (runcfg.EnsureRootKey). Not in ~/.ssh,
// where an agent might pick it up, nor in ~/.config, which dotfiles repos
// often publish.
func KeysDir() (string, error) { return dataPath("keys") }

// AuthDir holds what vmchamp auth notes for good (no secrets: the account
// of a login, which machine got a login and when). In the data dir: it
// outlives a reboot, which the runtime dir (engine.AuthDir: locks,
// sockets) does not, and ~/.config is what dotfiles repos publish.
func AuthDir() (string, error) { return dataPath("auth") }

// SettingsDir holds the SettingsFile of every project.
func SettingsDir() (string, error) { return configPath("projects") }

// ProjectsCacheDir holds the per-project files of CacheDir.
func ProjectsCacheDir() (string, error) {
	cache, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "projects"), nil
}

// RealPath is path with its symlinks followed, also those of a part that
// is not there yet (resolve).
func RealPath(path string) (string, error) { return resolve(path, 0) }

// Within tells whether path is root or lies under it; both clean.
func Within(path, root string) bool { return within(path, root) }
