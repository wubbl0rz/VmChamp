package main

// vmchamp setup KEY=VALUE…: the project's settings set from the command
// line, without the form; saved and applied as the form's save is
// (setup, runSetup).

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// init puts the keys into setup's page: KEYS:, wrapped.
func init() {
	p := pages["setup"]
	var lines []string
	line := " "
	for _, k := range settings.SetupKeys() {
		if len(line)+1+len(k) > 72 {
			lines, line = append(lines, line), " "
		}
		line += " " + k
	}
	p.extra = [2]string{"KEYS:", strings.Join(append(lines, line), "\n")}
	pages["setup"] = p
}

// pairRe matches a KEY=VALUE argument: a key is lower case and _.
var pairRe = regexp.MustCompile(`^[a-z_]+=`)

// splitPairs takes the KEY=VALUE arguments out of args: rest is the
// others (the project, flags), pairs nil if there is none.
func splitPairs(args []string) (rest, pairs []string) {
	for _, a := range args {
		if pairRe.MatchString(a) {
			pairs = append(pairs, a)
		} else {
			rest = append(rest, a)
		}
	}
	return rest, pairs
}

// checkPairs is a usage error for a pair of an unknown key, or a key
// given twice.
func checkPairs(pairs []string) {
	var seen []string
	for _, a := range pairs {
		k, _, _ := strings.Cut(a, "=")
		if !slices.Contains(settings.SetupKeys(), k) {
			commandError("setup", "unknown key %q: the keys are %s", k, strings.Join(settings.SetupKeys(), ", "))
		}
		if slices.Contains(seen, k) {
			commandError("setup", "%s is given twice", k)
		}
		seen = append(seen, k)
	}
}

// onlyNetworkPair is the mode of pairs if they are network=MODE alone.
func onlyNetworkPair(pairs []string) (string, bool) {
	if len(pairs) != 1 {
		return "", false
	}
	return strings.CutPrefix(pairs[0], "network=")
}

// setPairs sets pairs (KEY=VALUE, checkPairs') on s, on the host h, as
// the form would (settings.Set), in the order of the settings file's
// keys: backend before network and the sizes. name is the machine's
// name so far; a new one must not be fixed (nameFixed) nor taken
// (nameTaken). It returns the name.
func setPairs(s *settings.Settings, h settings.Host, pairs []string, name string, fixed bool, taken func(string) string) (string, error) {
	keys := settings.SetupKeys()
	pairs = slices.Clone(pairs)
	slices.SortStableFunc(pairs, func(a, b string) int {
		ka, _, _ := strings.Cut(a, "=")
		kb, _, _ := strings.Cut(b, "=")
		return slices.Index(keys, ka) - slices.Index(keys, kb)
	})
	for _, a := range pairs {
		k, v, _ := strings.Cut(a, "=")
		if k == "name" {
			switch {
			case v == name:
				continue
			case fixed:
				return "", fmt.Errorf("name: %s", fixedNote)
			case taken(v) != "":
				return "", fmt.Errorf("name: %s is taken by %s", v, taken(v))
			}
		}
		if err := s.Set(h, k, v); err != nil {
			return "", err
		}
		if k == "name" {
			name = v
		}
	}
	return name, nil
}
