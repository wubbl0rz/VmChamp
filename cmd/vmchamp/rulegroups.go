package main

// Rule groups a project's rules may use besides their own: vmchamp's
// (with the distros' mirrors), the user's global ones and the features';
// and what a new rules file suggests.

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

// distroGroup is d's group name without @: its family (debian for debian-sid).
func distroGroup(d *plan.Distro) string {
	n, _, _ := strings.Cut(d.Name, "-")
	return strings.TrimRight(n, "0123456789")
}

// distroGroups are each distro family's mirror hosts over all releases
// and architectures, so a group means the same everywhere.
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

// settingsDistro is the distro of the settings at path (the default if unreadable).
func settingsDistro(path string) *plan.Distro {
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return plan.Distros[0]
	}
	return s.Linux()
}

func projectDistro(p *project.Project) *plan.Distro {
	path, err := p.SettingsFile()
	if err != nil {
		return plan.Distros[0]
	}
	return settingsDistro(path)
}

// groupSources are the group levels for a machine of distro d (nil: no
// @distro): vmchamp's, the global groups file and every feature's (a name
// means the same everywhere). The last two are watched, so a running
// netd applies changes at once.
func groupSources(d *plan.Distro, groupsFile, featuresDir string) []egress.GroupSource {
	own := ""
	if d != nil {
		own = distroGroup(d)
	}
	return []egress.GroupSource{
		egress.Shipped(distroGroups(), own),
		egress.GlobalSource(groupsFile),
		featureSource(featuresDir),
	}
}

// featureSource is the groups of the built-in and the user's features in
// dir, reread on change. If a user feature fails to read, the last fully
// good groups stay in force (before any: those that did read), with a
// GroupsFileError.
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

// dirStat is a cheap change key of dir (names, sizes, times) and the newest time.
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

// dirKey is a change key of dir over names and contents (sha256).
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

// hostGroupSources are groupSources with this user's files.
func hostGroupSources(d *plan.Distro) []egress.GroupSource {
	gf, _ := project.GroupsFile()
	fd, _ := project.FeaturesDir()
	return groupSources(d, gf, fd)
}

func ruleSources(p *project.Project) []egress.GroupSource {
	return hostGroupSources(projectDistro(p))
}

// rulesSourcesOf are the group levels for netd's --rules file, from the
// settings and the user's files beside it.
func rulesSourcesOf(rulesPath string) []egress.GroupSource {
	return groupSources(settingsDistro(project.SettingsOfRules(rulesPath)),
		project.GroupsFileOfRules(rulesPath), project.FeaturesDirOfRules(rulesPath))
}

// parseRules parses p's rules file with the active timed rules first, as
// netd sees them; List stays the file's alone.
func parseRules(p *project.Project, data []byte) (*egress.Rules, []error) {
	rs, errs := egress.Parse(data, ruleSources(p))
	rs, _ = rs.WithTimed(projectTimed(p), timedNow())
	return rs, errs
}

// projectSettings are p's saved settings (nil: none or unreadable).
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

// hostCatalog is the built-in features plus the user's that read.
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

// rulesTemplate is p's new rules file, with its distro's and features' suggestions.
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

// featureRulesInfo lists the suggested rules of newly added features
// that p's rules file lacks. Nothing without a rules file: a new one
// gets them.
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

// projectGroupUses maps each group name (with @) to the projects whose
// rules use it, by a cheap text scan without parsing.
func projectGroupUses(names []string) map[string][]string {
	uses := map[string][]string{}
	for _, sn := range savedNames() {
		b, err := os.ReadFile(strings.TrimSuffix(sn.path, project.SettingsExt) + ".rules")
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
			if len(f) < 3 || f[0] != "allow" && f[0] != "deny" {
				continue
			}
			for _, n := range names {
				if usesGroup(f[2], n) && !slices.Contains(uses[n], who) {
					uses[n] = append(uses[n], who)
				}
			}
		}
	}
	return uses
}

func usesGroup(t, n string) bool {
	a, b, _ := strings.Cut(t, ":")
	return a == n || b == n
}

// groupChangeInfo says which projects use the changed or removed groups.
func groupChangeInfo(changed []string, verb string) []string {
	uses := projectGroupUses(changed)
	var lines []string
	for _, n := range changed {
		users := slices.Sorted(slices.Values(uses[n]))
		if len(users) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s: used by %s (running machines apply it at once)", n, verb, strings.Join(users, ", ")))
	}
	return lines
}

// suggestionNote is the --note for adding s, as the template's comment says.
func suggestionNote(s egress.Suggestion) string {
	switch {
	case s.From == "":
		return s.Why
	case s.Why == "":
		return s.From
	}
	return s.From + ": " + s.Why
}
