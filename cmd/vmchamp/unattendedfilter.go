package main

// vmchamp unattended groups and unattended filter: the groups and the
// network rules of a project as JSON, for programs, as vmchamp filter
// groups (show) and vmchamp filter show them to a person. On the host:
// the rules file is the user's own, so its comments are in it too (not
// so in the machine, vmchamp-info filter). Both only read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// unattendedGroupsOut is what vmchamp unattended groups prints. Fields
// are only added, none renamed or removed.
type unattendedGroupsOut struct {
	Name       string      `json:"name"`
	RulesFile  string      `json:"rules_file"`
	GlobalFile string      `json:"global_file"`
	Groups     []groupJSON `json:"groups"`
}

// groupJSON is a group in JSON.
type groupJSON struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // addresses, names or ports
	// Dynamic: @lan and @host, which netd resolves when it decides.
	Dynamic bool `json:"dynamic"`
	// Source: project (its rules file), global (the global groups
	// file), feature (Feature names it) or vmchamp (shipped).
	Source  string `json:"source"`
	Feature string `json:"feature,omitempty"`
	// Vmchamps: vmchamp's own (shipped or of a built-in feature): a
	// group of the user's of its name hides it.
	Vmchamps    bool     `json:"vmchamps"`
	Origin      string   `json:"origin"`         // as vmchamp filter groups shows it
	Line        int      `json:"line,omitempty"` // a project group's line in the rules file
	Description string   `json:"description,omitempty"`
	Include     []string `json:"include"`
	Exclude     []string `json:"exclude"`
	// Holds: an address or port group's content, computed (@lan: now).
	Holds  []string `json:"holds,omitempty"`
	Broken string   `json:"broken,omitempty"` // why it cannot be used
	// Hidden: a group of vmchamp's that the user's group of the same
	// name hides (HiddenBy: its origin); rules with the name use the
	// user's. Hides: on the user's group, the warning about the one it
	// hides.
	Hidden   bool          `json:"hidden"`
	HiddenBy string        `json:"hidden_by,omitempty"`
	Hides    string        `json:"hides,omitempty"`
	UsedBy   []ruleRefJSON `json:"used_by"`                    // the project's rules with the group
	Others   []string      `json:"used_by_projects,omitempty"` // a global group: other projects' rules use it
	Live     *groupLive    `json:"live,omitempty"`             // with @group, of a name group
}

// ruleRefJSON is a rule that uses a group: its number, or Timed its
// name (t1).
type ruleRefJSON struct {
	Num   int    `json:"num,omitempty"`
	Timed string `json:"timed,omitempty"`
	Text  string `json:"text"`
}

// groupSource splits a group's origin into its source and feature.
func groupSource(g egress.Group) (source, feature string) {
	if f, ok := strings.CutPrefix(g.Origin, "feature "); ok {
		return "feature", f
	}
	return g.Origin, ""
}

// groupOf is g of rs in JSON (hidden: a group of vmchamp's that by,
// one of the user's, hides).
func groupOf(p *project.Project, rs *egress.Rules, g egress.Group, hidden bool, by egress.Group) groupJSON {
	src, feat := groupSource(g)
	v := groupJSON{Name: g.Name, Kind: g.Kind.String(), Dynamic: g.Dynamic, Source: src, Feature: feat, Vmchamps: g.Vmchamps(),
		Origin: originWords(g), Line: g.Line, Description: g.Note,
		Include: append([]string{}, g.Include...), Exclude: append([]string{}, g.Exclude...), UsedBy: []ruleRefJSON{}}
	if hidden {
		v.Hidden, v.HiddenBy, v.Broken = true, originWords(by), g.Broken
		return v
	}
	_, broken, _ := rs.Group(g.Name)
	v.Broken = broken
	if g.Kind != egress.GroupName {
		v.Holds, _ = rs.Content(g.Name, netd.HostNetworks())
	}
	for _, r := range append(rs.List(), rs.Timed()...) {
		if r.Target == g.Name || r.Ports == g.Name {
			ref := ruleRefJSON{Num: r.Num, Text: r.Text}
			if r.Timed > 0 {
				ref = ruleRefJSON{Timed: r.Ref(), Text: r.Text}
			}
			v.UsedBy = append(v.UsedBy, ref)
		}
	}
	if h, ok := rs.HiddenOf(g.Name); ok {
		v.Hides = h.String()
	}
	if g.Origin == egress.OriginGlobal {
		v.Others = otherUsers(g.Name, p)
	}
	return v
}

// unattendedGroups is vmchamp unattended groups [@group ...] [name |
// dir]: every group the project's rules may use (vmchamp's hidden ones
// too, marked), or those named, with a name group's live part.
func unattendedGroups(ctx context.Context, args []string) error {
	fl := newFlags("unattended groups")
	var names, rest []string
	for _, a := range args {
		if strings.HasPrefix(a, "@") && !isHelp(a) {
			names = append(names, strings.ToLower(a))
		} else {
			rest = append(rest, a)
		}
	}
	p, _, err := load(ctx, fl, rest)
	if err != nil {
		return err
	}
	return groupsJSON(ctx, os.Stdout, p, names)
}

// groupsJSON writes unattended groups of p (names: only those, live).
func groupsJSON(ctx context.Context, w io.Writer, p *project.Project, names []string) error {
	path, _, rs, _, err := projectRules(p)
	if err != nil {
		return err
	}
	gpath, _ := project.GroupsFile()
	out := unattendedGroupsOut{Name: p.Name, RulesFile: path, GlobalFile: gpath, Groups: []groupJSON{}}
	for _, n := range names {
		if _, _, ok := rs.Group(n); !ok {
			return fmt.Errorf("no group %s (vmchamp unattended groups lists them)", n)
		}
	}
	for _, g := range sortedGroups(rs.Groups()) {
		if len(names) > 0 && !slices.Contains(names, g.Name) {
			continue
		}
		v := groupOf(p, rs, g, false, egress.Group{})
		if len(names) > 0 && g.Kind == egress.GroupName && v.Broken == "" {
			v.Live = groupLiveOf(ctx, p, rs, g)
		}
		out.Groups = append(out.Groups, v)
	}
	for _, h := range rs.Hidden() {
		if len(names) == 0 || slices.Contains(names, h.Group.Name) {
			out.Groups = append(out.Groups, groupOf(p, rs, h.Group, true, h.By))
		}
	}
	return writeJSON(w, out)
}

// writeJSON writes v as indented JSON.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// unattendedFilterOut is what vmchamp unattended filter prints. Fields
// are only added, none renamed or removed.
type unattendedFilterOut struct {
	Name    string `json:"name"`
	Network string `json:"network,omitempty"` // the project's mode: the rules count in filtered only
	File    string `json:"file"`              // the rules file
	// Rules are the rules file's rules in order, numbered as vmchamp
	// filter add --at and rm take them.
	Rules []filterRuleJSON `json:"rules"`
	// Timed are the timed rules in force, before Rules.
	Timed []timedRuleJSON `json:"timed"`
	// GroupsUsed are the groups the rules use (vmchamp unattended
	// groups tells each).
	GroupsUsed []string `json:"groups_used"`
	// Errors are those of the rules file's lines, of the global groups
	// file and of other levels (a feature); while there are any,
	// GoesBy says what the machine's netd goes by, LastGood when it
	// read the file last without errors (RFC 3339, by file: rules,
	// groups).
	Errors   []ruleErrorJSON   `json:"errors"`
	GoesBy   []string          `json:"goes_by,omitempty"`
	LastGood map[string]string `json:"last_good,omitempty"`
	// Warnings: rules that never match, rules with a group that cannot
	// be used, outside resolvers, entries twice, groups of vmchamp's
	// that the user's hide.
	Warnings []string `json:"warnings"`
	// SharedHosts are the rules that open a shared host (a CDN, a
	// cloud's storage): fine if meant.
	SharedHosts []sharedHostJSON `json:"shared_hosts"`
}

type filterRuleJSON struct {
	Num     int    `json:"num"`
	Line    int    `json:"line"` // in the rules file
	Text    string `json:"text"` // normalised
	Words   string `json:"words"`
	Comment string `json:"comment,omitempty"` // after # on its line
	Broken  string `json:"broken,omitempty"`
}

type timedRuleJSON struct {
	Ref   string `json:"ref"` // t1, as vmchamp filter rm takes it
	Text  string `json:"text"`
	Until string `json:"until"` // RFC 3339
	Words string `json:"words,omitempty"`
	Error string `json:"error,omitempty"` // it does not read now: it opens nothing
}

type ruleErrorJSON struct {
	File  string `json:"file"`           // rules, global, or the level (a feature)
	Line  int    `json:"line,omitempty"` // in that file
	Error string `json:"error"`
}

type sharedHostJSON struct {
	Rule  string           `json:"rule"` // rule 3, timed rule t1
	Text  string           `json:"text"`
	Line  string           `json:"line"` // in words
	Hosts []sharedTakeJSON `json:"hosts"`
}

type sharedTakeJSON struct {
	Host  string `json:"host"`
	Entry string `json:"entry,omitempty"` // the group entry that takes it
	Opens string `json:"opens"`
}

// unattendedFilter is vmchamp unattended filter [name | dir]: the
// project's rules as JSON.
func unattendedFilter(ctx context.Context, args []string) error {
	p, _, err := load(ctx, newFlags("unattended filter"), args)
	if err != nil {
		return err
	}
	return filterJSON(ctx, os.Stdout, p)
}

// filterJSON writes unattended filter of p.
func filterJSON(ctx context.Context, w io.Writer, p *project.Project) error {
	path, b, rs, errs, err := projectRules(p)
	if err != nil {
		return err
	}
	out := unattendedFilterOut{Name: p.Name, Network: projectNetwork(p), File: path, Rules: []filterRuleJSON{}, Timed: []timedRuleJSON{},
		GroupsUsed: []string{}, Errors: []ruleErrorJSON{}, Warnings: []string{}, SharedHosts: []sharedHostJSON{}}
	lines := strings.Split(string(b), "\n")
	for _, r := range rs.List() {
		v := filterRuleJSON{Num: r.Num, Line: r.Line, Text: r.Text, Words: ruleWords(rs, r), Broken: r.Broken()}
		if r.Line > 0 && r.Line <= len(lines) {
			if _, c, ok := strings.Cut(lines[r.Line-1], "#"); ok {
				v.Comment = strings.TrimSpace(c)
			}
		}
		out.Rules = append(out.Rules, v)
	}
	act := projectTimed(p)
	_, terrs := rs.WithTimed(act, timedNow())
	byRef := map[string]egress.Rule{}
	for _, r := range rs.Timed() {
		byRef[r.Ref()] = r
	}
	for i, t := range act {
		v := timedRuleJSON{Ref: egress.TimedRef(i), Text: t.Text, Until: t.Until.Format(time.RFC3339)}
		if r, ok := byRef[v.Ref]; ok {
			v.Words = ruleWords(rs, r)
		}
		for _, e := range terrs {
			if e.Ref == v.Ref {
				v.Error = e.Err.Error()
			}
		}
		out.Timed = append(out.Timed, v)
	}
	for _, g := range usedGroups(rs) {
		n, _, _ := strings.Cut(g, " ")
		out.GroupsUsed = append(out.GroupsUsed, n)
	}
	for _, r := range append(rs.List(), rs.Timed()...) {
		if r.Ports != "" && strings.HasPrefix(r.Ports, "@") && !slices.Contains(out.GroupsUsed, r.Ports) {
			out.GroupsUsed = append(out.GroupsUsed, r.Ports) // vmchamp's port groups, which usedGroups says in words
		}
	}
	if len(errs) > 0 {
		lerrs, global, others := ruleErrors(errs)
		for _, e := range lerrs {
			out.Errors = append(out.Errors, ruleErrorJSON{File: "rules", Line: lineOf(e), Error: e.Error()})
		}
		if global != nil {
			for _, e := range global.Errs {
				out.Errors = append(out.Errors, ruleErrorJSON{File: "global", Line: lineOf(e), Error: e.Error()})
			}
		}
		for _, e := range others {
			file := "other"
			var gfe *egress.GroupsFileError
			if errors.As(e, &gfe) {
				file = gfe.What
			}
			out.Errors = append(out.Errors, ruleErrorJSON{File: file, Error: e.Error()})
		}
		got := netdFiles(ctx, p)
		if len(lerrs) > 0 {
			out.GoesBy = append(out.GoesBy, "the rules file has errors: "+keepsWords("rules", got))
		}
		if global != nil {
			out.GoesBy = append(out.GoesBy, "the global groups file has errors: "+keepsWords("groups", got))
		}
		for k, t := range got {
			if !t.IsZero() {
				if out.LastGood == nil {
					out.LastGood = map[string]string{}
				}
				out.LastGood[k] = t.Format(time.RFC3339)
			}
		}
	}
	for _, s := range rs.Shadowed() {
		out.Warnings = append(out.Warnings, s.String())
	}
	for _, r := range rs.List() {
		if b := r.Broken(); b != "" && b != egress.BrokenByErrors {
			out.Warnings = append(out.Warnings, fmt.Sprintf("rule %d (%s): %s", r.Num, r.Text, b))
		}
	}
	for _, r := range rs.ResolverRules() {
		out.Warnings = append(out.Warnings, resolverWarning(r))
	}
	out.Warnings = append(out.Warnings, rs.Duplicates()...)
	out.Warnings = append(out.Warnings, hiddenWarnings(rs, 0)...)
	for _, s := range rs.SharedHosts() {
		v := sharedHostJSON{Rule: s.Rule.Label(), Text: s.Rule.Text, Line: s.String(), Hosts: []sharedTakeJSON{}}
		for _, t := range s.Hosts {
			v.Hosts = append(v.Hosts, sharedTakeJSON{Host: t.Host, Entry: t.Entry, Opens: t.Sum})
		}
		out.SharedHosts = append(out.SharedHosts, v)
	}
	return writeJSON(w, out)
}
