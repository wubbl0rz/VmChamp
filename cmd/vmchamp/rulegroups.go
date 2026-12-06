package main

// The groups a project's network rules may use besides their own
// (egress.GroupSource): vmchamp's (egress.Shipped, with the distros'
// package mirrors), the user's global ones (project.GroupsFile) and the
// features' (manifest key filter); and what a new rules file suggests.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// distroGroup is the name of d's group, without @: its family (debian
// for debian-sid, ubuntu for ubuntu24, alma for alma10).
func distroGroup(d *plan.Distro) string {
	n, _, _ := strings.Cut(d.Name, "-")
	return strings.TrimRight(n, "0123456789")
}

// distroGroups are the hosts of each distro family's package mirrors
// (plan.Distro.RepoHostsFor), of all its releases and architectures:
// the same everywhere.
func distroGroups() map[string][]string {
	gs := map[string][]string{}
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		g := distroGroup(d)
		arches := plan.Arches
		if d.Arches != nil {
			arches = d.Arches
		}
		for _, a := range arches {
			for _, h := range d.RepoHostsFor(a) {
				if !slices.Contains(gs[g], h) {
					gs[g] = append(gs[g], h)
				}
			}
		}
	}
	return gs
}

// settingsDistro is the distro of the settings at path (its default
// without a file or if it does not read).
func settingsDistro(path string) *plan.Distro {
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return plan.Distros[0]
	}
	return s.Linux()
}

// projectDistro is p's distro.
func projectDistro(p *project.Project) *plan.Distro {
	path, err := p.SettingsFile()
	if err != nil {
		return plan.Distros[0]
	}
	return settingsDistro(path)
}

// groupSources are the levels of groups of rules of a machine of
// distro d (@distro): vmchamp's, the user's global groups file and the
// features' (every feature's, built-in and the user's in featuresDir:
// their groups are global, a name means the same everywhere). The last
// two follow their files (egress.Watched): a running netd applies a
// change at once.
func groupSources(d *plan.Distro, groupsFile, featuresDir string) []egress.GroupSource {
	return []egress.GroupSource{
		egress.Shipped(distroGroups(), distroGroup(d)),
		egress.GlobalSource(groupsFile),
		featureSource(featuresDir),
	}
}

// featureSource is the groups of every feature: the built-in ones' and
// those of the user's in dir, read again when a file there changes (a
// change counts at once). A feature of the user's that does not read is
// an error of the source (egress.GroupsFileError): the groups of the
// last time all of them read stay in force; before that, those of the
// features that read (a rule with a group no level defines is broken
// then).
func featureSource(dir string) egress.GroupSource {
	var (
		good   []egress.Group
		goodAt time.Time
	)
	return egress.Watched(func() (string, time.Time) { return dirStat(dir) }, func() string { return dirKey(dir) }, func() ([]egress.Group, error) {
		b, err := guest.Builtin()
		if err != nil {
			return nil, err
		}
		u, uerr := guest.LoadUserFeatures(dir, b)
		gs := guest.FilterGroups(guest.CatalogWith(b, u))
		if uerr == nil {
			good = gs
			if _, goodAt = dirStat(dir); goodAt.IsZero() {
				goodAt = time.Now()
			}
			return gs, nil
		}
		e := &egress.GroupsFileError{What: "your features (" + dir + ")", Errs: []error{uerr}, Partial: true}
		if good != nil {
			e.Kept = goodAt
			return good, e
		}
		return gs, e
	})
}

// dirStat tells a change of the files in dir cheaply: their names,
// sizes and times; and the newest time.
func dirStat(dir string) (string, time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "error " + err.Error(), time.Time{}
	}
	var b strings.Builder
	var newest time.Time
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			fmt.Fprintf(&b, "%s ?\n", e.Name())
			continue
		}
		fmt.Fprintf(&b, "%s %d %d\n", e.Name(), fi.Size(), fi.ModTime().UnixNano())
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return b.String(), newest
}

// dirKey tells a change of the files in dir: their names and contents
// (sha256).
func dirKey(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "error " + err.Error()
	}
	var b strings.Builder
	for _, e := range ents {
		c, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			fmt.Fprintf(&b, "%s ?\n", e.Name())
			continue
		}
		fmt.Fprintf(&b, "%s %x\n", e.Name(), sha256.Sum256(c))
	}
	return b.String()
}

// hostGroupSources are groupSources with this user's files
// (project.GroupsFile, project.FeaturesDir).
func hostGroupSources(d *plan.Distro) []egress.GroupSource {
	gf, _ := project.GroupsFile()
	fd, _ := project.FeaturesDir()
	return groupSources(d, gf, fd)
}

// ruleSources are the levels of groups p's rules may use.
func ruleSources(p *project.Project) []egress.GroupSource {
	return hostGroupSources(projectDistro(p))
}

// rulesSourcesOf are those of the project whose rules file is
// rulesPath (netd's --rules), by its settings and the user's files
// beside it.
func rulesSourcesOf(rulesPath string) []egress.GroupSource {
	return groupSources(settingsDistro(project.SettingsOfRules(rulesPath)),
		project.GroupsFileOfRules(rulesPath), project.FeaturesDirOfRules(rulesPath))
}

// parseRules reads p's rules file data with the groups p may use.
// With p's timed rules in force now before them (vmchamp filter add
// --for): what decides is what netd goes by; List is the file's alone.
func parseRules(p *project.Project, data []byte) (*egress.Rules, []error) {
	rs, errs := egress.Parse(data, ruleSources(p))
	rs, _ = rs.WithTimed(projectTimed(p), timedNow())
	return rs, errs
}

// projectSettings are p's saved settings (nil: none, or they do not
// read).
func projectSettings(p *project.Project) *settings.Settings {
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, err := settings.Load(path)
	if err != nil {
		return nil
	}
	return s
}

// hostCatalog is the features of this user: the built-in ones and the
// user's that read.
func hostCatalog() map[string]*guest.Feature {
	b, err := guest.Builtin()
	if err != nil {
		return nil
	}
	var u map[string]*guest.Feature
	if dir, err := project.FeaturesDir(); err == nil {
		u, _ = guest.LoadUserFeatures(dir, b)
	}
	return guest.CatalogWith(b, u)
}

// rulesTemplate is what p's new rules file starts as: with the
// suggestions of its distro and of its features.
func rulesTemplate(p *project.Project) string {
	d := projectDistro(p)
	var sug []egress.Suggestion
	if s := projectSettings(p); s != nil {
		sug = guest.Suggestions(hostCatalog(), s.FeatureNames())
	}
	return egress.Template(egress.TemplateInfo{
		Groups:  egress.ShippedGroups(distroGroups(), distroGroup(d)),
		Distro:  distroGroup(d),
		Suggest: sug,
	})
}

// featureRulesInfo is what to say when p got the features added
// (setup): the rules each suggests that p's rules file does not have
// yet. Nothing without a rules file: a new one has the suggestions.
func featureRulesInfo(p *project.Project, added []string) []string {
	if len(added) == 0 {
		return nil
	}
	path, err := p.SafeRulesFile()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	rs, _ := parseRules(p, b)
	have := map[string]bool{}
	for _, r := range rs.List() {
		have[r.Text] = true
	}
	var lines []string
	group := ""
	cat := hostCatalog()
	for _, n := range added {
		var todo []egress.Suggestion
		for _, s := range guest.Suggestions(cat, []string{n}) {
			r, err := rs.ParseLine(s.Rule)
			if err == nil && have[r.Text] {
				continue
			}
			todo = append(todo, s)
			if g, ok := r.Group(); err == nil && ok && group == "" {
				group = g.Name
			}
		}
		if len(todo) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("feature %s suggests rules for network filtered:", n))
		for _, s := range todo {
			lines = append(lines, "  "+ui.Cyan(addCommand("", s.Rule, suggestionNote(s))))
		}
	}
	if group != "" {
		lines = append(lines, "what a group holds: "+ui.Cyan("vmchamp filter groups show "+group))
	}
	return lines
}

// addedFeatures are the features of s that before (nil: none) had not.
func addedFeatures(before, s *settings.Settings) []string {
	var had []string
	if before != nil {
		had = before.FeatureNames()
	}
	var added []string
	for _, n := range s.FeatureNames() {
		if !slices.Contains(had, n) {
			added = append(added, n)
		}
	}
	return added
}

// groupUse is how the projects' rules files have a group: the projects
// that use it in a rule, those that define a group of its name.
type groupUse struct {
	users, definers []string
}

// projectGroupUses scans every project's rules file (beside its saved
// settings) for the groups names (with @), as text: cheap, no parse.
func projectGroupUses(names []string) map[string]groupUse {
	uses := map[string]groupUse{}
	for _, sn := range savedNames() {
		b, err := os.ReadFile(strings.TrimSuffix(sn.path, ".conf") + ".rules")
		if err != nil {
			continue
		}
		who := sn.name
		if sn.owner == "scratch" {
			who = "scratch " + sn.name
		}
		for l := range strings.Lines(strings.ToLower(string(b))) {
			l, _, _ = strings.Cut(l, "#")
			f := strings.Fields(l)
			if len(f) < 2 {
				continue
			}
			for _, n := range names {
				u := uses[n]
				switch {
				case f[0] == "group" && f[1] == n && !slices.Contains(u.definers, who):
					u.definers = append(u.definers, who)
				case (f[0] == "allow" || f[0] == "deny") && len(f) > 2 && usesGroup(f[2], n) && !slices.Contains(u.users, who):
					u.users = append(u.users, who)
				}
				uses[n] = u
			}
		}
	}
	return uses
}

// usesGroup tells whether the target:ports t names the group n.
func usesGroup(t, n string) bool {
	a, b, _ := strings.Cut(t, ":")
	return a == n || b == n
}

// groupChangeInfo is what to say of the groups (names) that changed
// (verb: "changed", "removed"):
// which projects use them; a running machine's netd applies it at once.
func groupChangeInfo(changed []string, verb string) []string {
	uses := projectGroupUses(changed)
	var lines []string
	for _, n := range changed {
		users := slices.Sorted(slices.Values(uses[n].users))
		if len(users) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s: used by %s (running machines apply it at once)", n, verb, strings.Join(users, ", ")))
	}
	return lines
}

// suggestionNote is the --note of the command that adds s: whose it is
// and why, as the rules template's comment of it says.
func suggestionNote(s egress.Suggestion) string {
	switch {
	case s.From == "":
		return s.Why
	case s.Why == "":
		return s.From
	}
	return s.From + ": " + s.Why
}
