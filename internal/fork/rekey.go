package fork

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Keyed is one of a project's files (or its home) that its key names
// (project.Project.Key, of its absolute directory): where it is for one
// directory (From) and for another (To).
type Keyed struct {
	What     string // "settings", "rules", "home", ...
	From, To string
}

// keyedFiles are the project's paths its key names, by what they are:
// all of them but the locks (the cache dir's machine and bridge locks
// are made anew; rm --leftovers lists an old one), settings first.
// Fork sends the settings, the rules, the custom setup and the home of
// them; the rest is
// this host's (the record of refusals, the git hooks seen,
// the logs).
func keyedFiles(p *project.Project) []struct {
	what string
	path func() (string, error)
} {
	return []struct {
		what string
		path func() (string, error)
	}{
		{"settings", p.SettingsFile},
		{"rules", p.RulesFile},
		{"custom setup", p.CustomFile},
		{"record of blocks", p.BlockedFile},
		{"git hooks seen", p.GitSeenFile},
		{"mounts record", p.MountsFile},
		{"home", p.HomeDir},
		{"nix store", p.NixDiskFile},
		{"nix volume", p.NixVolumeFile},
		{"build log", p.BuildLogFile},
		{"bridge log", p.BridgeLogFile},
		{"custom log", p.CustomLogFile},
		{"custom state", p.CustomStateFile},
	}
}

// RekeyPlan is what of the project from is there, with where each goes
// for the project to (another directory, the same name). An error if
// to has any of them already (Conflict).
func RekeyPlan(from, to *project.Project) ([]Keyed, error) {
	froms, tos := keyedFiles(from), keyedFiles(to)
	var plan []Keyed
	var taken []string
	for i := range froms {
		f, err := froms[i].path()
		if err != nil {
			return nil, err
		}
		t, err := tos[i].path()
		if err != nil {
			return nil, err
		}
		if f == t {
			continue
		}
		if _, err := os.Lstat(t); err == nil {
			taken = append(taken, froms[i].what+" "+t)
		}
		if _, err := os.Lstat(f); err == nil {
			plan = append(plan, Keyed{What: froms[i].what, From: f, To: t})
		}
	}
	if len(taken) > 0 {
		return plan, &Conflict{Dir: to.Dir, Taken: taken}
	}
	return plan, nil
}

// Conflict is RekeyPlan's error: the project of Dir has files of its
// own (Taken: what and where).
type Conflict struct {
	Dir   string
	Taken []string
}

func (c *Conflict) Error() string {
	return fmt.Sprintf("%s has a project of its own already (%s)", c.Dir, strings.Join(c.Taken, ", "))
}

// Rekey moves the files of the project from (RekeyPlan) to the names of
// the project to, and rewrites its settings for to's directory
// (settings.Rekeyed: the name stays, name). The settings go last: until
// then vmchamp sees the project where it was. An error undoes what it
// did. It returns what it moved, by what.
func Rekey(from, to *project.Project, name string) ([]string, error) {
	plan, err := RekeyPlan(from, to)
	if err != nil {
		return nil, err
	}
	var undo []func()
	fail := func(err error) ([]string, error) {
		slices.Reverse(undo)
		for _, u := range undo {
			u()
		}
		return nil, err
	}
	var moved []string
	var conf *Keyed
	for _, k := range plan {
		if k.What == "settings" {
			conf = &k
			continue
		}
		if err := os.MkdirAll(filepath.Dir(k.To), 0o700); err != nil {
			return fail(err)
		}
		if err := renameNoReplace(k.From, k.To); err != nil {
			return fail(err)
		}
		undo = append(undo, func() { os.Rename(k.To, k.From) })
		moved = append(moved, k.What)
	}
	if conf != nil {
		b, err := os.ReadFile(conf.From)
		if err != nil {
			return fail(err)
		}
		if err := fsutil.WriteFile(conf.To, settings.Rekeyed(b, to.Dir, name), 0o600); err != nil {
			return fail(err)
		}
		if err := os.Remove(conf.From); err != nil && !errors.Is(err, fs.ErrNotExist) {
			os.Remove(conf.To)
			return fail(err)
		}
		moved = append([]string{"settings"}, moved...)
	}
	return moved, nil
}

// ErrOtherFS is MoveDir's error when the new place is on another
// filesystem: a rename cannot, a copy is the user's (mv).
var ErrOtherFS = errors.New("on another filesystem")

// MoveDir renames the directory from to to, never over something there.
func MoveDir(from, to string) error {
	err := renameNoReplace(from, to)
	if errors.Is(err, syscall.EXDEV) {
		return ErrOtherFS
	}
	return err
}
