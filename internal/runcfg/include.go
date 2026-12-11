package runcfg

// The Include line in ~/.ssh/config: fixed by vmchamp self repair,
// removed by vmchamp self uninstall.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// IncludeState is where an ssh config has vmchamp's Include.
type IncludeState int

const (
	IncludeTop     IncludeState = iota // before any Host or Match: for every host
	IncludeMissing                     // none
	IncludeLate                        // only after a Host or Match line: ssh reads it for that block alone
)

// String is the state in a few words, for repair's line.
func (s IncludeState) String() string {
	switch s {
	case IncludeMissing:
		return "missing"
	case IncludeLate:
		return "below a Host line"
	}
	return "at the top"
}

// includeMatch tells which lines of an ssh config are the Include line
// want (a Setup's). Another setup's names its subdir; the default one's
// is any Include of ~/.ssh/vmchamp/ but those (the user may have written
// it in a way of their own).
func includeMatch(want string) func(line string) bool {
	sub := ""
	if i := strings.Index(want, "vmchamp/"+setupPrefix); i >= 0 {
		sub, _, _ = strings.Cut(want[i+len("vmchamp/"):], "/")
		sub = "vmchamp/" + sub + "/"
	}
	return func(line string) bool {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.EqualFold(f[0], "Include") || !strings.Contains(line, "vmchamp/") {
			return false
		}
		if sub != "" {
			return strings.Contains(line, sub)
		}
		return !strings.Contains(line, "vmchamp/"+setupPrefix)
	}
}

// blockStart tells whether line starts a Host or Match block.
func blockStart(line string) bool {
	f := strings.Fields(line)
	return len(f) >= 1 && (strings.EqualFold(f[0], "Host") || strings.EqualFold(f[0], "Match"))
}

// IncludeOf is where config has the Include line want (a Setup's): one
// before the first Host or Match line is at the top, whatever else there
// is.
func IncludeOf(config, want string) IncludeState {
	vmchampInclude := includeMatch(want)
	state := IncludeMissing
	inBlock := false
	for line := range strings.Lines(config) {
		switch {
		case blockStart(line):
			inBlock = true
		case vmchampInclude(line):
			if !inBlock {
				return IncludeTop
			}
			state = IncludeLate
		}
	}
	return state
}

// withoutInclude is config without the Include line want (a Setup's) and
// the comment and blank line EnsureInclude added with it; other setups'
// lines stay.
func withoutInclude(config, want string) string {
	vmchampInclude := includeMatch(want)
	lines := strings.SplitAfter(config, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) == includeComment && i+1 < len(lines) && vmchampInclude(lines[i+1]) {
			continue // the Include below goes next
		}
		if vmchampInclude(l) {
			// The blank line EnsureInclude put after its head.
			if len(out) == 0 && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "" {
				i++
			}
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

// sshConfigPath is home's ~/.ssh/config.
func sshConfigPath(home string) string { return filepath.Join(home, ".ssh", "config") }

// CheckInclude is where home's ~/.ssh/config has the Include line want (a
// Setup's; missing without the file).
func CheckInclude(home, want string) (IncludeState, error) {
	b, err := os.ReadFile(sshConfigPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return IncludeMissing, nil
	}
	if err != nil {
		return IncludeMissing, err
	}
	return IncludeOf(string(b), want), nil
}

// FixInclude puts the Include line want (a Setup's) at the top of home's
// ~/.ssh/config, adding it or moving it above any Host or Match line; it
// returns the state it found.
func FixInclude(home, want string) (IncludeState, error) {
	path := sshConfigPath(home)
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return IncludeMissing, err
	}
	state := IncludeOf(string(b), want)
	switch state {
	case IncludeMissing:
		_, err = EnsureInclude(home, want)
	case IncludeLate:
		err = writeSSHConfig(path, withInclude(withoutInclude(string(b), want), want))
	}
	return state, err
}

// RemoveInclude takes the Include line want (a Setup's) out of home's
// ~/.ssh/config and reports whether it was there; other setups' lines
// stay. A file left empty is removed, as vmchamp made it.
func RemoveInclude(home, want string) (bool, error) {
	path := sshConfigPath(home)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out := withoutInclude(string(b), want)
	if out == string(b) {
		return false, nil
	}
	if strings.TrimSpace(out) == "" {
		// Only vmchamp's lines were in it: EnsureInclude made it. A
		// symlink (dotfiles) stays, emptied.
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
			return true, os.Remove(path)
		}
	}
	return true, writeSSHConfig(path, out)
}
