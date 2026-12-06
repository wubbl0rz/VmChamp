package runcfg

// The Include line in ~/.ssh/config: checked and set right by vmchamp
// self repair (FixInclude), taken out by vmchamp self uninstall
// (RemoveInclude).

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
		return "below a Host or Match line, where it applies to that block only"
	}
	return "at the top"
}

// vmchampInclude tells whether line is an Include of vmchamp's entries
// (as HasInclude).
func vmchampInclude(line string) bool {
	f := strings.Fields(line)
	return len(f) >= 2 && strings.EqualFold(f[0], "Include") && strings.Contains(line, "vmchamp/")
}

// blockStart tells whether line starts a Host or Match block.
func blockStart(line string) bool {
	f := strings.Fields(line)
	return len(f) >= 1 && (strings.EqualFold(f[0], "Host") || strings.EqualFold(f[0], "Match"))
}

// IncludeOf is where config has vmchamp's Include: one before the first
// Host or Match line is at the top, whatever else there is.
func IncludeOf(config string) IncludeState {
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

// withoutInclude is config without vmchamp's Include lines and the
// comment EnsureInclude put above one, nor the blank line it put below
// at the top. Other lines stay as they are.
func withoutInclude(config string) string {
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

// CheckInclude is where home's ~/.ssh/config has vmchamp's Include
// (missing without the file).
func CheckInclude(home string) (IncludeState, error) {
	b, err := os.ReadFile(sshConfigPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return IncludeMissing, nil
	}
	if err != nil {
		return IncludeMissing, err
	}
	return IncludeOf(string(b)), nil
}

// FixInclude puts vmchamp's Include at the top of home's ~/.ssh/config
// if it is not there: added if missing (EnsureInclude), moved up from
// below a Host or Match line. It returns the state it found.
func FixInclude(home string) (IncludeState, error) {
	path := sshConfigPath(home)
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return IncludeMissing, err
	}
	state := IncludeOf(string(b))
	switch state {
	case IncludeMissing:
		_, err = EnsureInclude(home)
	case IncludeLate:
		err = writeSSHConfig(path, withInclude(withoutInclude(string(b))))
	}
	return state, err
}

// RemoveInclude takes vmchamp's Include lines (and the comment vmchamp
// put above) out of home's ~/.ssh/config, the rest as it was; it
// reports whether there were any. A file left empty goes: vmchamp made
// it (EnsureInclude). Without the file it does nothing.
func RemoveInclude(home string) (bool, error) {
	path := sshConfigPath(home)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out := withoutInclude(string(b))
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
