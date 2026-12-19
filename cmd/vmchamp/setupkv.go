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
	p.extra = [2]string{"KEYS:", keyLines("  ", 72)}
	pages["setup"] = p
}

// keyLines are setup's keys, each line indent and keys, at most width
// columns.
func keyLines(indent string, width int) string {
	var lines []string
	line := indent
	for _, k := range settings.SetupKeys() {
		if line != indent && len(line)+1+len(k) > width {
			lines, line = append(lines, line), indent
		}
		if line != indent {
			line += " "
		}
		line += k
	}
	return strings.Join(append(lines, line), "\n")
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

// checkPairs fails on an unknown key or a key given twice to cmd.
func checkPairs(cmd string, pairs []string) {
	var seen []string
	for _, a := range pairs {
		k, _, _ := strings.Cut(a, "=")
		if !slices.Contains(settings.SetupKeys(), k) {
			commandError(cmd, "unknown key %q; the keys are:\n%s", k, keyLines("    ", 60)) // fits a narrow terminal too
		}
		if slices.Contains(seen, k) {
			commandError(cmd, "%s is given twice", k)
		}
		seen = append(seen, k)
	}
}

// untilStopPair is the mode of a network=MODE-until-stop among pairs.
func untilStopPair(pairs []string) (string, bool) {
	for _, a := range pairs {
		if v, ok := strings.CutPrefix(a, "network="); ok {
			return settings.ParseUntilStop(v)
		}
	}
	return "", false
}

// pairValue is the value of key among pairs, "" when it is not there.
func pairValue(pairs []string, key string) string {
	for _, a := range pairs {
		if v, ok := strings.CutPrefix(a, key+"="); ok {
			return v
		}
	}
	return ""
}

func onlyNetworkPair(pairs []string) (string, bool) {
	if len(pairs) != 1 {
		return "", false
	}
	return strings.CutPrefix(pairs[0], "network=")
}

// setPairs applies pairs to s like the form (settings.Set), in
// settings.ApplyOrder: backend before network and sizes, features last. A
// new name must not be
// fixed or taken. It returns the name.
func setPairs(s *settings.Settings, h settings.Host, pairs []string, name string, fixed bool, taken func(string) string) (string, error) {
	keys := settings.ApplyOrder()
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
