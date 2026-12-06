package main

// vmchamp filter groups: the groups the network rules may use, the
// same for every project. The user's own are the global ones, in
// project.GroupsFile as group blocks (a rules file has none); vmchamp's
// own and the features' are shown only. In a terminal it opens the
// filter view on the groups, which changes the global ones; without
// one it lists them. filter groups show is of a project: which of its
// rules use the group.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// groupsSubs are the subcommands of filter groups.
var groupsSubs = []string{"show"}

// globalGroupsHead is what a new global groups file starts as.
const globalGroupsHead = `# Your groups, for the network rules of every project (vmchamp filter
# groups). Only group blocks:
#
#   group @office
#     include 10.10.0.0/16
#     exclude 10.10.5.0/24
#
# all includes first, then what is excluded; a blank line ends a group.
# A name means the same everywhere: no feature of yours may have it
# too; a group of vmchamp's of the same name is hidden by yours.
# A change applies to every project that uses the group, running
# machines at once.
`

// filterGroupsCmd is filter groups, or filter groups show [name | dir]
// [--verbose] @group.
func filterGroupsCmd(ctx context.Context, pos []string, o filterOpts) error {
	sub := ""
	if len(pos) > 0 && slices.Contains(groupsSubs, pos[0]) {
		sub, pos = pos[0], pos[1:]
	}
	if *o.verbose && sub != "show" {
		commandError("filter", "--verbose is an option of filter groups show")
	}
	if sub == "" {
		if len(pos) > 0 {
			commandError("filter", "filter groups takes nothing else: the groups are the same for every project (one in full: vmchamp filter groups show @name)")
		}
		if tuiTerminal() {
			return globalGroupsTUI(ctx)
		}
		return groupsList(os.Stdout)
	}
	// The machine: a first word that is no group, before one.
	tgt := ""
	if len(pos) > 0 && !strings.HasPrefix(pos[0], "@") && (sub == "" || len(pos) > 1) {
		tgt, pos = pos[0], pos[1:]
	}
	if tgt != "" && len(pos) == 0 {
		if _, err := target(ctx, tgt); err != nil {
			commandError("filter", "%s: a group's name starts with @ (@%s)", tgt, strings.ToLower(tgt))
		}
	}
	for _, g := range pos[:min(len(pos), 1)] {
		if g != strings.ToLower(g) && strings.HasPrefix(g, "@") {
			commandError("filter", "%s: a group's name is lower case (%s)", g, strings.ToLower(g))
		}
	}
	switch {
	case len(pos) != 1:
		commandError("filter", "which group? As in: vmchamp filter groups show @office")
	case len(pos) > 0 && !strings.HasPrefix(pos[0], "@"):
		commandError("filter", "%s: a group's name starts with @, as @office", pos[0])
	}
	p, err := target(ctx, tgt)
	if err != nil {
		return err
	}
	if err := isProject(p); err != nil {
		return err
	}
	return groupsShow(ctx, p, os.Stdout, pos[0], *o.verbose)
}

// isProject refuses p if it is no vmchamp project: it has no settings
// (vmchamp setup makes them).
func isProject(p *project.Project) error {
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return noSettingsYet(p)
	} else if err != nil {
		return err
	}
	return nil
}

// projectRules are p's rules file (path), its content and its rules.
func projectRules(p *project.Project) (path string, data []byte, rs *egress.Rules, errs []error, err error) {
	path, data, err = readRulesFile(p)
	if err != nil {
		return "", nil, nil, nil, err
	}
	rs, errs = parseRules(p, data)
	return path, data, rs, errs, nil
}

// originRank orders groups for the list: the global ones, the
// features', vmchamp's.
func originRank(g egress.Group) int {
	switch {
	case g.Origin == egress.OriginGlobal:
		return 1
	case g.Origin == egress.OriginShipped:
		return 3
	}
	return 2
}

// sortedGroups are gs as the list shows them: by origin, vmchamp's by
// kind (ports, addresses, names), else by name.
func sortedGroups(gs []egress.Group) []egress.Group {
	gs = slices.Clone(gs)
	kindRank := map[egress.GroupKind]int{egress.GroupPort: 0, egress.GroupAddr: 1, egress.GroupName: 2}
	slices.SortStableFunc(gs, func(a, b egress.Group) int {
		if c := originRank(a) - originRank(b); c != 0 {
			return c
		}
		if a.Origin == egress.OriginShipped {
			return kindRank[a.Kind] - kindRank[b.Kind]
		}
		return strings.Compare(a.Name, b.Name)
	})
	return gs
}

// groupShort is g's content in short, for the list.
func groupShort(g egress.Group) string {
	if g.Dynamic {
		return g.Note
	}
	s := strings.Join(g.Include, ", ")
	if len(g.Exclude) > 0 {
		s += " without " + strings.Join(g.Exclude, ", ")
	}
	return s
}

// groupsList is filter groups without a terminal: every group the
// rules may use (the same for every project; no @distro, which is a
// machine's), with kind, origin and content in short. No project
// needed.
func groupsList(w io.Writer) error {
	rs, _ := egress.Parse(nil, hostGroupSources(nil))
	gs := rs.Groups()
	// vmchamp's hidden ones too, marked, after the user's.
	for _, h := range rs.Hidden() {
		gs = append(gs, h.Group)
	}
	gpath, _ := project.GroupsFile()
	home, _ := os.UserHomeDir()
	fmt.Fprintln(w, ui.Bold("groups")+"  of the network rules"+ui.Aside(tildeHome(gpath, home)))
	writeGroups(w, rs, sortedGroups(gs))
	if !slices.ContainsFunc(gs, func(g egress.Group) bool { return g.Origin == egress.OriginGlobal }) {
		ui.Problem(w, ui.KindHint, "no groups of yours yet: in a terminal this makes one", "vmchamp filter groups")
	}
	ui.Problem(w, ui.KindHint, "one group in full, with the rules that use it", "vmchamp filter groups show @name")
	return nil
}

// writeGroups writes the table of gs of rs, then what is wrong with
// them and what they hide.
func writeGroups(w io.Writer, rs *egress.Rules, gs []egress.Group) {
	var rows [][]string
	for _, g := range gs {
		origin := originWords(g)
		if hiddenGroup(rs, g) {
			origin += ", hidden"
		}
		rows = append(rows, []string{g.Name, groupKindWords(g), origin, groupShort(g)})
	}
	if len(gs) > 0 {
		ui.Table(w, []string{"name", "kind", "origin", "content"}, rows)
	}
	for _, g := range gs {
		if _, broken, _ := rs.Group(g.Name); broken != "" && !hiddenGroup(rs, g) {
			ui.Warn(w, "%s cannot be used: %s", g.Name, broken)
		}
	}
	for _, h := range rs.Hidden() {
		ui.Warn(w, "%s", h)
	}
}

// hiddenGroup tells whether g is a group of vmchamp's that one of the
// user's of rs hides.
func hiddenGroup(rs *egress.Rules, g egress.Group) bool {
	_, ok := rs.HiddenOf(g.Name)
	return ok && g.Vmchamps()
}

// groupsShow is filter groups show @g: the group as written, what it
// holds (an address group with excludes: how many networks, each with
// verbose; @lan and @host now), where it comes from and which rules use
// it.
func groupsShow(ctx context.Context, p *project.Project, w io.Writer, name string, verbose bool) error {
	_, _, rs, _, err := projectRules(p)
	if err != nil {
		return err
	}
	g, broken, ok := rs.Group(name)
	if !ok {
		return fmt.Errorf("no group %s (vmchamp filter groups lists them)", name)
	}
	fmt.Fprintf(w, "%s · %s · %s\n", ui.Bold(g.Name), groupKindWords(g), originWords(g))
	if g.Note != "" {
		fmt.Fprintf(w, "  %s\n", ui.Dim(g.Note))
	}
	for _, e := range g.Include {
		fmt.Fprintf(w, "  include %s\n", e)
	}
	for _, e := range g.Exclude {
		fmt.Fprintf(w, "  exclude %s\n", e)
	}
	switch {
	case broken != "":
		ui.Warn(w, "it cannot be used: %s", broken)
	case name == "@host":
		fmt.Fprintf(w, "  holds the host's 127.0.0.1, %s\n", hostAliasWords(ctx, p))
	default:
		for _, l := range groupHolds(rs, g, verbose) {
			fmt.Fprintln(w, "  "+l)
		}
	}
	if g.Kind == egress.GroupName {
		fmt.Fprintln(w, "  "+ui.Dim("names only: the rule says protocol and port, as allow name/https "+name+":@https"))
		if strings.Contains(g.Note, "package mirrors") {
			fmt.Fprintln(w, "  "+ui.Dim("package managers fetch over http and https: allow name/http "+name+":@http and allow name/https "+name+":@https"))
		}
	}
	users := groupUsers(rs, name)
	for _, r := range users {
		fmt.Fprintf(w, "  used by rule %d: %s\n", r.Num, r.Text)
	}
	if h, ok := rs.HiddenOf(name); ok {
		ui.Warn(w, "%s", h)
		fmt.Fprintf(w, "  %s\n", ui.Dim(fmt.Sprintf("%s's %s (hidden): %s", h.Group.Origin, name, groupShort(h.Group))))
	}
	if len(users) == 0 {
		fmt.Fprintf(w, "  %s\n", ui.Dim("used by no rule of "+p.Name))
	}
	if g.Origin == egress.OriginGlobal {
		if others := otherUsers(name, p); len(others) > 0 {
			fmt.Fprintf(w, "  used by the rules of %s too\n", strings.Join(others, ", "))
		}
	}
	if g.Kind == egress.GroupName && broken == "" {
		writeGroupLive(w, p, groupLiveOf(ctx, p, rs, g), users, time.Now(), verbose)
	}
	return nil
}

// hostAliasWords is where p's machine reaches the host (@host): its
// address while it runs.
func hostAliasWords(ctx context.Context, p *project.Project) string {
	if m, err := ownVM(ctx, p, io.Discard); err == nil && m != nil && m.Running() && m.Net.Valid() {
		return "at " + m.Net.HostAlias().String() + " in " + p.Name + "'s machine"
	}
	return "at the machine's host address (vmchamp-info shows it while the machine runs)"
}

// groupHolds are the lines of what g of rs holds, computed, where that
// is not plain from its entries: @lan now; an address group with
// excludes as how many networks (each with verbose); the ports of a
// port group with excludes; the names of a name group but those it
// excludes.
func groupHolds(rs *egress.Rules, g egress.Group, verbose bool) []string {
	content, _ := rs.Content(g.Name, netd.HostNetworks())
	switch {
	case g.Dynamic:
		return []string{fmt.Sprintf("holds now: %s %s", cmp.Or(strings.Join(content, ", "), "nothing"), ui.Dim("(changes with the host's networks)"))}
	case g.Kind == egress.GroupName && len(g.Exclude) > 0:
		return []string{fmt.Sprintf("holds: %s, but %s", strings.Join(g.Include, ", "), strings.Join(g.Exclude, ", "))}
	case g.Kind == egress.GroupAddr && len(g.Exclude) > 0 && !verbose:
		return []string{fmt.Sprintf("holds: %s without %s = %d %s %s", strings.Join(g.Include, ", "), strings.Join(g.Exclude, ", "),
			len(content), plural(len(content), "network"), ui.Dim("(each: --verbose)"))}
	case g.Kind == egress.GroupAddr && len(g.Exclude) > 0:
		return append([]string{fmt.Sprintf("holds %d %s:", len(content), plural(len(content), "network"))}, indent(content, "  ")...)
	case g.Kind == egress.GroupPort && !slices.Equal(content, g.Include):
		return []string{"holds: " + strings.Join(content, ", ")}
	}
	return nil
}

// indent is each of ls with in before it.
func indent(ls []string, in string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = in + l
	}
	return out
}

// otherUsers are the projects but p whose rules use the group name.
func otherUsers(name string, p *project.Project) []string {
	var out []string
	for _, u := range projectGroupUses([]string{name})[name] {
		if p == nil || u != p.Name {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return out
}

// lineOf is the line of a rules error, 0 if it has none.
func lineOf(err error) int {
	var le *egress.LineError
	if errors.As(err, &le) {
		return le.Line
	}
	return 0
}
