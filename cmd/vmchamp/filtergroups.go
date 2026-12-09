package main

// vmchamp filter groups: the groups network rules may use, the same for
// every project. Only the user's global groups (project.GroupsFile) are
// editable; vmchamp's and the features' are shown read-only.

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

var groupsSubs = []string{"show"}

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
	// A first word that is not a group names the machine.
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

func projectRules(p *project.Project) (path string, data []byte, rs *egress.Rules, errs []error, err error) {
	path, data, err = readRulesFile(p)
	if err != nil {
		return "", nil, nil, nil, err
	}
	rs, errs = parseRules(p, data)
	return path, data, rs, errs, nil
}

// originRank orders groups: global, features', vmchamp's.
func originRank(g egress.Group) int {
	switch {
	case g.Origin == egress.OriginGlobal:
		return 1
	case g.Origin == egress.OriginShipped:
		return 3
	}
	return 2
}

// sortedGroups sorts by origin, then vmchamp's by kind, others by name.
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

// groupsList lists every group without needing a project, so no @distro
// (that is per machine).
func groupsList(w io.Writer) error {
	rs, _ := egress.Parse(nil, hostGroupSources(nil))
	gs := rs.Groups()
	// Also vmchamp's groups hidden by the user's, marked.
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

// hiddenGroup tells whether a user group hides vmchamp's g.
func hiddenGroup(rs *egress.Rules, g egress.Group) bool {
	_, ok := rs.HiddenOf(g.Name)
	return ok && g.Vmchamps()
}

// groupsShow is filter groups show @g: the group, what it resolves to,
// its origin and which rules use it.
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

// hostAliasWords is @host's address while the machine runs.
func hostAliasWords(ctx context.Context, p *project.Project) string {
	if m, err := ownVM(ctx, p, io.Discard); err == nil && m != nil && m.Running() && m.Net.Valid() {
		return "at " + m.Net.HostAlias().String() + " in " + p.Name + "'s machine"
	}
	return "at the machine's host address (vmchamp-info shows it while the machine runs)"
}

// groupHolds resolves g where its entries alone do not say what it holds:
// @lan now, or a group with excludes.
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

func indent(ls []string, in string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = in + l
	}
	return out
}

// otherUsers are the other projects whose rules use the group.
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

func lineOf(err error) int {
	var le *egress.LineError
	if errors.As(err, &le) {
		return le.Line
	}
	return 0
}
