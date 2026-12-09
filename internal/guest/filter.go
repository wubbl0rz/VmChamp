package guest

// A feature's part in network mode filtered (manifest key filter): groups
// of names usable in every project's rules, and rules suggested
// (commented out) in a new rules file. Nothing is installed, so it is not
// in the feature's Hash.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// Filter is a manifest's filter: groups by name without their @, each a
// list of names (name or *.name), and suggested rules, each a rule line
// with "# what for" after it.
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

// check checks f's group names and entries, and that suggestions read as
// rules with the feature's and vmchamp's groups; groups of other levels
// are checked by CheckFilters.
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
// feature, then name.
func FilterGroups(cat map[string]*Feature) []egress.Group {
	var gs []egress.Group
	for _, n := range slices.Sorted(maps.Keys(cat)) {
		gs = append(gs, cat[n].Filter.groups(n, !cat[n].User)...)
	}
	return gs
}

// Suggestions are what the features names suggest for a new rules file,
// in the order of names; names not in cat are skipped.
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

// CheckFilters checks the features' filters against every level of
// groups (srcs): each suggestion reads as a rule, and no group name is
// taken twice on the same side (user's or vmchamp's). A user group hiding
// one of vmchamp's is allowed (egress.Rules.Hidden). Errors name the
// feature.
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
