package main

// vmchamp setup KEY=VALUE…: sets the project's settings without the form,
// saved and applied like the form's save.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// init lists the keys on setup's help page.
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

var pairRe = regexp.MustCompile(`^[a-z_]+=`)

// splitPairs separates KEY=VALUE arguments from the rest; pairs is nil if
// there are none.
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

// checkPairs fails on an unknown key or a key given twice.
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

func onlyNetworkPair(pairs []string) (string, bool) {
	if len(pairs) != 1 {
		return "", false
	}
	return strings.CutPrefix(pairs[0], "network=")
}

// setPairs applies pairs to s like the form (settings.Set), in SetupKeys
// order so backend comes before network and sizes. A new name must not be
// fixed or taken. It returns the name.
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
