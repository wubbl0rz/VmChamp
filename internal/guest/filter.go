package guest

// A feature's part in network mode filtered (manifest key filter): its
// groups of names, usable in every project's rules (like the global
// ones: a name means the same everywhere), and the rules a new rules
// file of a project with the feature suggests, commented out. Nothing
// of it is installed: it is not in the feature's Hash.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// Filter is a manifest's filter: groups by name without their @
// ("docker-hub": the group @docker-hub), each a list of names (a name or
// *.name, no addresses or ports), and suggested rules, each a rule line
// with its comment after # saying what for ("allow name/https
// @docker-hub:@https  # docker pull").
type Filter struct {
	Groups  map[string][]string `json:"groups,omitempty" toml:"groups,omitempty"`
	Suggest []string            `json:"suggest,omitempty" toml:"suggest,omitempty"`
}

// MaxFilterGroups and MaxGroupEntries bound a feature's groups.
const (
	MaxFilterGroups = 16
	MaxGroupEntries = 64
	MaxSuggest      = 16
)

// check reads f (nil: none) of the feature name: group names and
// entries (names only), and suggestions that read as rules with the
// feature's own groups and vmchamp's; a group of another level they use
// is checked with every level (CheckFilters).
func (f *Filter) check(name string) error {
	if f == nil {
		return nil
	}
	fail := func(format string, a ...any) error {
		return fmt.Errorf("feature %s: filter: "+format, append([]any{name}, a...)...)
	}
	if len(f.Groups) > MaxFilterGroups {
		return fail("more than %d groups", MaxFilterGroups)
	}
	if len(f.Suggest) > MaxSuggest {
		return fail("more than %d suggestions", MaxSuggest)
	}
	for _, g := range f.groups(name, false) {
		if err := egress.CheckGroupName(g.Name); err != nil {
			return fail("groups: %v", err)
		}
		if len(g.Include) > MaxGroupEntries {
			return fail("groups: %s: more than %d entries", g.Name, MaxGroupEntries)
		}
		kind, errs := egress.CheckGroup(g)
		if len(errs) > 0 {
			return fail("groups: %v", errs[0])
		}
		if kind != egress.GroupName {
			return fail("groups: %s holds %s: a feature's groups hold names (example.com, *.example.com)", g.Name, kind)
		}
	}
	srcs := []egress.GroupSource{egress.Shipped(nil, ""), egress.StaticSource(f.groups(name, false)...)}
	for _, s := range f.Suggest {
		sug := ParseSuggestion(s)
		if sug.Rule == "" {
			return fail("suggest %q: no rule (want a rule line, # what it is for)", s)
		}
		_, err := egress.ParseRule(sug.Rule, srcs)
		var unknown *egress.UnknownGroupError
		if err != nil && !errors.As(err, &unknown) {
			return fail("suggest %q: %v", sug.Rule, err)
		}
	}
	return nil
}

// groups are f's groups as egress has them, sorted by name; builtIn:
// of a built-in feature (vmchamp's: the user's groups hide them).
func (f *Filter) groups(feature string, builtIn bool) []egress.Group {
	if f == nil {
		return nil
	}
	var gs []egress.Group
	for _, n := range slices.Sorted(maps.Keys(f.Groups)) {
		var in []string
		for _, e := range f.Groups[n] {
			in = append(in, strings.ToLower(strings.TrimSpace(e)))
		}
		gs = append(gs, egress.Group{Name: "@" + strings.ToLower(n), Kind: egress.GroupName, Include: in,
			Origin: egress.FeatureOrigin(feature), Note: "feature " + feature + ": " + hostsShort(in), BuiltIn: builtIn})
	}
	return gs
}

// hostsShort is what a feature's group says it is for: its first two
// names, and how many more.
func hostsShort(in []string) string {
	if len(in) <= 2 {
		return strings.Join(in, ", ")
	}
	return fmt.Sprintf("%s, %s and %d more", in[0], in[1], len(in)-2)
}

// ParseSuggestion reads a suggestion: the rule, then after # what it is
// for.
func ParseSuggestion(s string) egress.Suggestion {
	rule, why, _ := strings.Cut(s, "#")
	return egress.Suggestion{Rule: strings.Join(strings.Fields(rule), " "), Why: strings.TrimSpace(why)}
}

// FilterGroups are the groups of every feature of cat, sorted by
// feature, then name; those of built-in features (not Feature.User)
// are vmchamp's (egress.Group.BuiltIn).
func FilterGroups(cat map[string]*Feature) []egress.Group {
	var gs []egress.Group
	for _, n := range slices.Sorted(maps.Keys(cat)) {
		gs = append(gs, cat[n].Filter.groups(n, !cat[n].User)...)
	}
	return gs
}

// Suggestions are what the features names of cat suggest for a new
// rules file, in the order of names (From: "feature docker"); names not
// in cat are left out.
func Suggestions(cat map[string]*Feature, names []string) []egress.Suggestion {
	var out []egress.Suggestion
	for _, n := range names {
		f, ok := cat[n]
		if !ok || f.Filter == nil {
			continue
		}
		for _, s := range f.Filter.Suggest {
			sug := ParseSuggestion(s)
			sug.From = egress.FeatureOrigin(n)
			out = append(out, sug)
		}
	}
	return out
}

// CheckFilters checks the filter parts of the features names of cat
// with every level of groups (srcs: vmchamp's with the distros', the
// global ones, the features' of cat): each suggestion reads as a rule,
// and no group of theirs has a name another level of its side has (the
// user's: global, the user's features; vmchamp's: shipped, the
// built-in features); one of the user's that hides one of vmchamp's is
// no error (egress.Rules.Hidden). The errors name the feature.
func CheckFilters(cat map[string]*Feature, names []string, srcs []egress.GroupSource) []error {
	_, levelErrs := egress.Parse(nil, srcs)
	var errs []error
	for _, n := range names {
		f, ok := cat[n]
		if !ok || f.Filter == nil {
			continue
		}
		origin := egress.FeatureOrigin(n)
		for _, e := range levelErrs {
			if mentions(e.Error(), origin) {
				errs = append(errs, fmt.Errorf("feature %s: filter: %v", n, e))
			}
		}
		for _, s := range f.Filter.Suggest {
			sug := ParseSuggestion(s)
			if _, err := egress.ParseRule(sug.Rule, srcs); err != nil {
				errs = append(errs, fmt.Errorf("feature %s: filter: suggest %q: %v", n, sug.Rule, err))
			}
		}
	}
	return errs
}

// mentions tells whether the error text msg names origin as a whole
// ("feature docker", not "feature docker-x").
func mentions(msg, origin string) bool {
	for i := 0; ; {
		j := strings.Index(msg[i:], origin)
		if j < 0 {
			return false
		}
		end := i + j + len(origin)
		if end == len(msg) || !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789._+-", rune(msg[end])) {
			return true
		}
		i = end
	}
}
