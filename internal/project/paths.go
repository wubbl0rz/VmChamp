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
// hash of Dir, which keeps two projects with the same directory name apart
// and stays when setup names the machine otherwise (that name is in the
// settings file key names). A scratch machine has no Dir: its name instead.
func (p *Project) key() string {
	base := p.Name
	if p.Dir != "" {
		base = Sanitize(filepath.Base(p.Dir), "project")
	}
	sum := sha256.Sum256([]byte(p.Dir))
	return base + "-" + hex.EncodeToString(sum[:4])
}

// HomeDir is where the VM user's home lives on the host with a persistent
// home (vmchamp setup): home/<key> in DataDir. Not in the cache dir: it holds the user's files.
func (p *Project) HomeDir() (string, error) {
	return dataPath("home", p.key())
}

// SettingsFile holds what vmchamp setup asked: projects/<key>.conf in
// ConfigDir. On the host, not in the project: the answers fit this machine and user.
func (p *Project) SettingsFile() (string, error) {
	return configPath("projects", p.key()+".conf")
}

// ConfigFile is vmchamp's own settings, for every project (package
// config): config in ConfigDir.
func ConfigFile() (string, error) {
	return configPath("config")
}

// FeaturesDir holds the user's own features, <name>.toml each, in the
// format of vmchamp's built-in ones (guest.ParseFeature):
// features in ConfigDir; beside the projects' settings, for every project.
func FeaturesDir() (string, error) {
	return configPath("features")
}

// GroupsFile is the user's global groups of network rules (group blocks
// only, egress.GlobalSource): groups in ConfigDir; every project's rules may use them.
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

// RulesFile is the network rules of network mode filtered (netd reads it,
// egress.Filter): <key>.rules next to SettingsFile, scratch machines'
// too; vmchamp filter writes it. What reads or writes it takes
// SafeRulesFile.
func (p *Project) RulesFile() (string, error) {
	return configPath("projects", p.key()+".rules")
}

// CustomFile is the project's custom setup (package custom):
// <key>.custom.sh beside SettingsFile, scratch machines' too; vmchamp
// setup writes it. What reads it takes SafeCustomFile.
func (p *Project) CustomFile() (string, error) {
	return configPath("projects", p.key()+".custom.sh")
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
	return strings.TrimSuffix(rulesPath, ".rules") + ".conf"
}

// BlockedFile is the record of what network mode filtered refused
// (package blocks, blocks.Path of RulesFile): <key>.blocked beside the
// rules; the machine's netd writes it, rm removes it.
func (p *Project) BlockedFile() (string, error) {
	return configPath("projects", p.key()+".blocked")
}

// TimedRulesFile holds the project's timed rules (vmchamp filter add
// --for, egress.ParseTimed): <key>.timed beside the rules, vmchamp's own
// file, not the user's (the rules file stays as the user wrote it); the
// machine's netd reads it (TimedFileOfRules), rm removes it.
func (p *Project) TimedRulesFile() (string, error) {
	return configPath("projects", p.key()+".timed")
}

// GitSeenFile is the record of what in a mounted project's .git runs
// programs on the host (hostgit.Seen), as start last saw it: <key>.githooks
// beside the settings; start and status warn of what is new, rm
// removes it.
func (p *Project) GitSeenFile() (string, error) {
	return configPath("projects", p.key()+".githooks")
}

// TimedFileOfRules is the TimedRulesFile beside the RulesFile
// rulesPath: for netd, which knows only the rules file.
func TimedFileOfRules(rulesPath string) string {
	return strings.TrimSuffix(rulesPath, ".rules") + ".timed"
}

// SafeRulesFile is RulesFile, an error if the file is looked up through
// a directory entry (lookups: the file itself, a dir on the way, a
// symlink's target) in the project directory or the home on the host
// (HomeDir): the machine writes there, and must not widen its own rules.
// CheckPlace checks this and more (every machine's trees, every file
// netd reads again) at each start.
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

// resolve is path with its symlinks followed, also those of a part that
// is not there yet: the parts that are not there are kept as they are,
// and a symlink to nothing is followed to where it points. depth counts
// the symlinks followed so.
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

// BuildLogFile holds the whole output of the last build of the base image
// for the project, in CacheDir.
func (p *Project) BuildLogFile() (string, error) { return p.cacheFile(".build.log") }

// BridgeLockFile is the lock of the project's vmchamp-open bridge (see
// package bridge), which holds its PID, in CacheDir.
func (p *Project) BridgeLockFile() (string, error) { return p.cacheFile(".bridge.lock") }

// MachineLockFile is the flock that start, stop and the bridge take
// before they look at the project's machine and start or stop it, so that
// they do not both, in CacheDir.
func (p *Project) MachineLockFile() (string, error) { return p.cacheFile(".machine.lock") }

// BridgeLogFile is what the project's vmchamp-open bridge logs, in CacheDir.
func (p *Project) BridgeLogFile() (string, error) { return p.cacheFile(".bridge.log") }

// cacheFile is the project's file with suffix ext in the cache dir.
func (p *Project) cacheFile(ext string) (string, error) {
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

// RemoveHome removes a home dir from HomeDir (or the dir of all of them)
// with everything in it. Some tools leave read-only directories in a home,
// Go's module cache for one, which os.RemoveAll alone cannot empty: if it
// fails, the directories are made writable and it tries again.
//
// The machine writes in a home: nothing here follows a symlink in it.
// os.RemoveAll removes a link, not what it points to; WalkDir does not
// go into one; chmodDir changes a directory only (O_NOFOLLOW), also if
// one was swapped for a link after the walk saw it.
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

// chmodDir sets the mode of the directory path, an error if it is a
// symlink (or no directory): through a descriptor opened without
// following one, not os.Chmod, which would change what it points to.
func chmodDir(path string, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(mode)
}

// Key is what names the project's files on the host (see key): the
// name, a dash and 8 hex digits. For vmchamp status, which matches files
// to machines and projects.
func (p *Project) Key() string { return p.key() }

// HomesDir holds the homes kept on the host, one per HomeDir.
func HomesDir() (string, error) { return dataPath("home") }

// ForkDir holds the journals of vmchamp fork's receives (package fork):
// the temp dirs each made, for the next one to remove if it broke off.
// fork in DataDir.
func ForkDir() (string, error) { return dataPath("fork") }

// KeysDir holds vmchamp's root key (runcfg.EnsureRootKey):
// keys in DataDir. Not in ~/.ssh,
// where an agent might pick it up, nor in ~/.config, which dotfiles
// repos often keep.
func KeysDir() (string, error) { return dataPath("keys") }

// SettingsDir holds the SettingsFile of every project.
func SettingsDir() (string, error) { return configPath("projects") }

// ProjectsCacheDir holds the per-project files of CacheDir:
// BuildLogFile, BridgeLockFile, BridgeLogFile and MachineLockFile (and
// the image record of an older vmchamp, <key>.image).
func ProjectsCacheDir() (string, error) {
	cache, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "projects"), nil
}
