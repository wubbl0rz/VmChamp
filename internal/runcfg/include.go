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
	IncludeBehind                      // at the top, but another setup's line comes before the default setup's
)

// String is the state in a few words, for repair's line.
func (s IncludeState) String() string {
	switch s {
	case IncludeMissing:
		return "missing"
	case IncludeLate:
		return "below a Host line"
	case IncludeBehind:
		return "behind another setup's line"
	}
	return "at the top"
}

// includeMatch tells which lines of an ssh config are the Include line
// want (a Setup's): those that include the same setup's entries
// (includeSetup), however the user spelled the path.
func includeMatch(want string) func(line string) bool {
	wantSub, _ := includeSetup(want)
	return func(line string) bool {
		sub, ok := includeSetup(line)
		return ok && sub == wantSub
	}
}

// isDefaultInclude tells whether want (a Setup's Include line) is the
// default setup's.
func isDefaultInclude(want string) bool {
	sub, ok := includeSetup(want)
	return ok && sub == ""
}

// includeSetup is the dir under SSHDir whose entries line includes: "" for
// the default setup's, setup-<hash> for another setup's; ok is false for
// a line that is no vmchamp Include. It is one only when its single
// path is ~/.ssh/vmchamp/*.conf or ~/.ssh/vmchamp/setup-<hash>/*.conf
// (~/ written out, or relative: ssh takes that in ~/.ssh); any other
// Include is the user's, even of a dir named vmchamp.
func includeSetup(line string) (sub string, ok bool) {
	f := strings.Fields(line)
	if len(f) != 2 || !strings.EqualFold(f[0], "Include") {
		return "", false
	}
	p := f[1]
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		p = p[1 : len(p)-1]
	}
	switch {
	case strings.HasPrefix(p, "~/.ssh/"):
		p = strings.TrimPrefix(p, "~/.ssh/")
	case strings.HasPrefix(p, "/"):
		i := strings.LastIndex(p, "/.ssh/vmchamp/")
		if i < 0 || strings.Contains(p[:i], "/.ssh/") {
			return "", false
		}
		p = p[i+len("/.ssh/"):]
	case strings.HasPrefix(p, "~"), strings.HasPrefix(p, "$"), strings.HasPrefix(p, "%"):
		return "", false
	}
	if p == "vmchamp/*.conf" {
		return "", true
	}
	rest, isOurs := strings.CutPrefix(p, "vmchamp/"+setupPrefix)
	hash, tail, cut := strings.Cut(rest, "/")
	if !isOurs || !cut || tail != "*.conf" || len(hash) != 12 || strings.Trim(hash, "0123456789abcdef") != "" {
		return "", false
	}
	return setupPrefix + hash, true
}

// defaultFirst tells whether config has the default setup's Include line
// before every other setup's, or no default line at all (nothing to
// order then: only the default setup adds it): ssh takes a host's first
// entry, so `ssh NAME.vmchamp` reaches the default setup's NAME when two
// setups have one.
func defaultFirst(config string) bool {
	other := false
	for line := range strings.Lines(config) {
		if sub, ok := includeSetup(line); ok {
			if sub == "" {
				return !other
			}
			other = true
		}
	}
	return true
}

// insertInclude is config with want (a Setup's Include line) added: the
// default setup's at the very top, another setup's right below the
// default setup's line when that is at the top (the default setup comes
// first), else at the top.
func insertInclude(config, want string) string {
	if isDefaultInclude(want) {
		return withInclude(config, want)
	}
	isDefault := includeMatch(IncludeLine)
	n := 0
	for line := range strings.Lines(config) {
		n += len(line)
		if blockStart(line) {
			break
		}
		if isDefault(line) {
			if !strings.HasSuffix(line, "\n") {
				return config + "\n" + want + "\n"
			}
			return config[:n] + want + "\n" + config[n:]
		}
	}
	return withInclude(config, want)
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
			// The blank line EnsureInclude put after its head (also
			// one below another setup's head: no two blank lines left).
			atTop := len(out) == 0 || strings.TrimSpace(out[len(out)-1]) == ""
			if atTop && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "" {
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
// ~/.ssh/config, adding it or moving it above any Host or Match line, and
// the default setup's line before every other setup's; it returns the
// state it found (IncludeBehind: only the order was wrong).
func FixInclude(home, want string) (IncludeState, error) {
	var state IncludeState
	err := updateSSHConfig(home, true, func(config string, _ bool) (string, error) {
		state = IncludeOf(config, want)
		switch state {
		case IncludeMissing:
			config = insertInclude(config, want)
		case IncludeLate:
			config = insertInclude(withoutInclude(config, want), want)
		}
		if !defaultFirst(config) {
			config = withInclude(withoutInclude(config, IncludeLine), IncludeLine)
			if state == IncludeTop {
				state = IncludeBehind
			}
		}
		return config, nil
	})
	return state, err
}

// RemoveInclude takes the Include line want (a Setup's) out of home's
// ~/.ssh/config and reports whether it was there; other setups' lines
// stay. A file left empty is removed, as vmchamp made it.
func RemoveInclude(home, want string) (bool, error) {
	removed := false
	err := updateSSHConfig(home, false, func(config string, exists bool) (string, error) {
		out := withoutInclude(config, want)
		removed = exists && out != config
		if !removed {
			return config, nil
		}
		if strings.TrimSpace(out) == "" {
			// Only vmchamp's lines were in it: EnsureInclude made it. A
			// symlink (dotfiles) stays, emptied.
			if fi, err := os.Lstat(sshConfigPath(home)); err == nil && fi.Mode().IsRegular() {
				return removeConfig, nil
			}
		}
		return out, nil
	})
	return removed && err == nil, err
}
