package main

// vmchamp features: the features there are (built-in and the user's own
// in project.FeaturesDir), and the user's own made, edited, removed and
// tried (featuretest.go). Which features a project has stays setup's
// (features=).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// featuresCommands are the subcommands of vmchamp features.
var featuresCommands = []string{"new", "edit", "rm", "test"}

// featuresOpts are vmchamp features' options (those of test).
type featuresOpts struct {
	names, vm, container, all *bool
	distro, from              *string
}

func featuresFlags() (*flag.FlagSet, featuresOpts) {
	fl := newFlags("features")
	var o featuresOpts
	o.names = fl.Bool("names", false, "only the names, one per line (for scripts)")
	o.from = fl.String("from", "", "new: a copy of this feature, built-in or yours, not the template")
	o.container = fl.Bool("container", false, "test: in containers (the default)")
	o.vm = fl.Bool("vm", false, "test: in VMs")
	o.all = fl.Bool("all", false, "test: in containers and VMs")
	o.distro = fl.String("distro", "", "test: the Linuxes, by name, comma-separated (debian,alma9),\n"+
		"or all (every one setup offers); default one of each family:\n"+
		strings.Join(defaultTestDistros(), " "))
	return fl, o
}

// parseInterleaved parses args with fl, options also after the
// positionals (features test build --vm), and returns the positionals.
func parseInterleaved(fl *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		parseFlags(fl, args)
		if fl.NArg() == 0 {
			return pos
		}
		rest := fl.Args()
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// features is vmchamp features [new|edit|rm|test <name>].
func features(ctx context.Context, args []string) error {
	fl, o := featuresFlags()
	pos := parseInterleaved(fl, args)
	if len(pos) == 0 {
		if *o.vm || *o.container || *o.all || *o.distro != "" {
			commandError(fl.Name(), "--vm, --container, --all and --distro are test's: vmchamp features test <name>")
		}
		if *o.from != "" {
			commandError(fl.Name(), "--from is new's: vmchamp features new <name> --from <feature>")
		}
		return listFeatures(os.Stdout, *o.names)
	}
	sub := pos[0]
	if !slices.Contains(featuresCommands, sub) {
		commandError(fl.Name(), "unknown %q: one of %s, or none to list them", sub, strings.Join(featuresCommands, ", "))
	}
	if len(pos) != 2 {
		commandError(fl.Name(), "features %s takes one name", sub)
	}
	if *o.names || (sub != "test" && (*o.vm || *o.container || *o.all || *o.distro != "")) || (sub != "new" && *o.from != "") {
		commandError(fl.Name(), "options are test's (--from new's, --names the list's)")
	}
	name := pos[1]
	dir, err := project.FeaturesDir()
	if err != nil {
		return err
	}
	b, err := guest.Builtin()
	if err != nil {
		return err
	}
	switch sub {
	case "new":
		return newFeature(ctx, dir, name, *o.from, b)
	case "edit":
		return editFeature(ctx, dir, name, b)
	case "rm":
		return rmFeature(ctx, dir, name, b)
	}
	return testFeature(ctx, name, o)
}

// userFeatureFile is the file of the user's feature name in dir.
func userFeatureFile(dir, name string) string { return filepath.Join(dir, name+guest.Ext) }

// featureFamilies is how the list shows the families f has entries for.
func featureFamilies(f *guest.Feature) string {
	fams := f.Families()
	switch len(fams) {
	case len(guest.Families):
		return "all"
	case 0:
		return "none"
	}
	return strings.Join(fams, ",")
}

// featureRequires is how the list shows where f fits (its requires):
// "vm", "vm; debian,fedora", "any".
func featureRequires(f *guest.Feature) string {
	if t := f.Requires.Text(); t != "" {
		return t
	}
	return "any"
}

// listFeatures prints the features there are: this project's marked,
// built-in or the user's own, the distro families each has entries for,
// where it fits (requires: backends, Linuxes) and its summary; names:
// only the names.
func listFeatures(w io.Writer, names bool) error {
	b, err := guest.Builtin()
	if err != nil {
		return err
	}
	dir, err := project.FeaturesDir()
	if err != nil {
		return err
	}
	u, uerr := guest.LoadUserFeatures(dir, b)
	cat := guest.CatalogWith(b, u)
	all := slices.Sorted(func(yield func(string) bool) {
		for n := range cat {
			if !yield(n) {
				return
			}
		}
	})
	if names {
		for _, n := range all {
			fmt.Fprintln(w, n)
		}
		return nil
	}
	used, pname := projectFeatureNames()
	var rows [][]string
	for _, n := range all {
		f := cat[n]
		of := "built-in"
		if f.User {
			of = "yours"
		}
		mark := "  "
		if slices.Contains(used, n) {
			mark = ui.Cyan("*") + " "
		}
		rows = append(rows, []string{mark + n, of, featureFamilies(f), featureRequires(f), f.Summary})
	}
	ui.Table(w, []string{"  name", "of", "families", "requires", "summary"}, rows)
	switch {
	case pname == "":
	case len(used) == 0:
		fmt.Fprintf(w, "\n%s has no features (%s chooses them).\n", pname, ui.Cyan("vmchamp setup"))
	default:
		fmt.Fprintf(w, "\n%s %s's (%s chooses them).\n", ui.Cyan("*"), pname, ui.Cyan("vmchamp setup"))
	}
	fmt.Fprintf(w, "yours are in %s %s %s\n", tildeHome(dir, homeDir()), ui.Dim("·"), ui.Cyan("vmchamp features new NAME"))
	if uerr != nil {
		ui.Warn(w, "your features: %v", uerr)
	}
	return nil
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// projectFeatureNames are the features of the current directory's
// project, and its name; "" if it has no settings.
func projectFeatureNames() ([]string, string) {
	p, err := project.Find(".")
	if err != nil {
		return nil, ""
	}
	if p, err = withSavedName(p); err != nil {
		return nil, ""
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil, ""
	}
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return nil, ""
	}
	return s.FeatureNames(), p.Name
}

// ownFeature checks that name can be a feature of the user's: a valid
// name, not a built-in one.
func ownFeature(name, verb string, builtin map[string]*guest.Feature) error {
	if !guest.ValidName(name) {
		return fmt.Errorf("%q is no feature name: lower case letters, digits, . _ + -", name)
	}
	if _, ok := builtin[name]; ok {
		return fmt.Errorf("%s is a built-in feature: it cannot be %s; %s makes one of your own", name, verb, ui.Cyan("vmchamp features new <name>"))
	}
	return nil
}

// newFeature makes the user's feature name of featureTemplate, or as a
// copy of the feature from (built-in or the user's) if from is not
// empty, and opens it in the editor (editFeatureFile).
func newFeature(ctx context.Context, dir, name, from string, builtin map[string]*guest.Feature) error {
	if err := ownFeature(name, "made anew", builtin); err != nil {
		return err
	}
	path := userFeatureFile(dir, name)
	if project.IsFile(path) {
		return fmt.Errorf("%s is there already: %s", path, ui.Cyan("vmchamp features edit "+name))
	}
	text := featureTemplate(name)
	if from != "" {
		var err error
		if text, err = featureCopy(dir, name, from); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s is there already: %s", path, ui.Cyan("vmchamp features edit "+name))
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return editFeatureFile(ctx, os.Stdout, path, name, builtin)
}

// featureCopy is the manifest of the feature from (built-in, else the
// user's in dir), as the user's new feature name begins: a first line
// that says where it came from, then the manifest as it is.
func featureCopy(dir, name, from string) (string, error) {
	b, of := []byte(nil), "built-in"
	if src, ok := guest.BuiltinSource(from); ok {
		b = src
	} else if p := userFeatureFile(dir, from); guest.ValidName(from) && project.IsFile(p) {
		var err error
		if b, err = os.ReadFile(p); err != nil {
			return "", err
		}
		of = "yours"
	} else {
		return "", fmt.Errorf("no feature %s to copy: %s lists them", from, ui.Cyan("vmchamp features"))
	}
	return fmt.Sprintf("# copied from %s (%s); change it, then vmchamp features test %s\n", from, of, name) + string(b), nil
}

// editFeature opens the user's feature name in the editor
// (editFeatureFile); a built-in one cannot be.
func editFeature(ctx context.Context, dir, name string, builtin map[string]*guest.Feature) error {
	if err := ownFeature(name, "edited", builtin); err != nil {
		return err
	}
	path := userFeatureFile(dir, name)
	if !project.IsFile(path) {
		return fmt.Errorf("you have no feature %s (%s): %s makes it", name, path, ui.Cyan("vmchamp features new "+name))
	}
	return editFeatureFile(ctx, os.Stdout, path, name, builtin)
}

// editFeatureFile opens path in $VISUAL or $EDITOR (else vi) and, once
// the editor is closed, checks the feature (checkFeature, then its
// filter with every level of groups: checkFeatureFilter): an error is
// said, and with a terminal the editor offered again; warnings only
// said, and which projects use a group of its that changed.
func editFeatureFile(ctx context.Context, w io.Writer, path, name string, builtin map[string]*guest.Feature) error {
	old, _ := os.ReadFile(path)
	groupsFile, err := project.GroupsFile()
	if err != nil {
		return err
	}
	for {
		if err := runEditor(ctx, path); err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// What a filter error costs: its groups and suggestions only.
		cost := "projects with " + name + " fail to start until it does"
		warns, err := checkFeature(name, b, builtin)
		var hides []string
		if err == nil {
			if hides, err = checkFeatureFilter(name, b, builtin, filepath.Dir(path), groupsFile); err != nil {
				cost = "a running machine keeps the features' groups of the last time all read; one started now has none of its groups (rules with them are broken) until it does"
			}
		}
		if err == nil {
			for _, m := range warns {
				ui.Warn(w, "%s", m)
			}
			for _, h := range hides {
				ui.Warn(w, "%s", h)
			}
			for _, l := range groupChangeInfo(changedGroups(name, old, b), "changed") {
				ui.Hint(w, "%s", l)
			}
			fmt.Fprintf(w, "%s saved: %s tries it, %s gives it to a project\n", name, ui.Cyan("vmchamp features test "+name), ui.Cyan("vmchamp setup"))
			return nil
		}
		fmt.Fprintf(w, "%s: %v\n", path, err)
		if !ui.Interactive() {
			return fmt.Errorf("%s does not read: %s", path, cost)
		}
		again, aerr := ui.Confirm(ctx, stdin, w, "open it again?", true)
		if aerr != nil {
			return aerr
		}
		if !again {
			return fmt.Errorf("%s does not read: %s (%s)", path, cost, ui.Cyan("vmchamp features edit "+name))
		}
	}
}

// checkFeature checks the manifest b of the user's feature name: an
// error if it does not read (guest.ParseFeature: the format, known
// keys, allowed values) or is too large; else warnings: a family
// without an entry, no summary, nothing to install, groups.
func checkFeature(name string, b []byte, builtin map[string]*guest.Feature) (warns []string, err error) {
	f, err := guest.ParseFeature(name, b)
	if err != nil {
		return nil, err
	}
	if c, _ := f.Canonical(); len(c) > guest.MaxUserFeature {
		return nil, fmt.Errorf("larger than %d KiB without its comments", guest.MaxUserFeature>>10)
	}
	if _, ok := builtin[name]; ok {
		return nil, fmt.Errorf("%s is a built-in feature: name yours otherwise", name)
	}
	fams := f.Families()
	for _, fam := range guest.Families {
		if !slices.Contains(fams, fam.Name) {
			warns = append(warns, fmt.Sprintf("no entry for %s (%s): it fails to install there", fam.Name, familyDistros(fam)))
		}
	}
	if s := strings.TrimSpace(f.Summary); s == "" || strings.HasPrefix(s, "TODO") {
		warns = append(warns, "no summary yet: setup and vmchamp features show it")
	}
	if installsNothing(f) {
		warns = append(warns, "it installs nothing yet: no packages, sources or script")
	}
	if len(f.Groups) > 0 {
		warns = append(warns, fmt.Sprintf("it puts the user in %s: a project with sudo=false refuses it", strings.Join(f.Groups, ", ")))
	}
	return warns, nil
}

// checkFeatureFilter checks the filter (groups, suggestions) of the
// user's feature name, its manifest b (it reads: checkFeature), with
// every level of groups: vmchamp's, the global ones (groupsFile), every
// feature's (the user's in dir, name's as b has it), and the groups the
// projects' rules files define. A name means the same everywhere: a
// group of name's that another of the user's defines is an error, and
// so is a suggestion that does not read. One that hides one of
// vmchamp's (shipped, a built-in feature's) is not: hides are warnings
// lines of those.
func checkFeatureFilter(name string, b []byte, builtin map[string]*guest.Feature, dir, groupsFile string) (hides []string, err error) {
	f, err := guest.ParseFeature(name, b)
	if err != nil {
		return nil, err
	}
	if f.Filter == nil {
		return nil, nil
	}
	f.User = true
	u, _ := guest.LoadUserFeatures(dir, builtin)
	cat := guest.CatalogWith(builtin, u)
	cat[name] = f
	srcs := []egress.GroupSource{
		egress.Shipped(distroGroups(), ""),
		egress.GlobalSource(groupsFile),
		egress.StaticSource(guest.FilterGroups(cat)...),
	}
	errs := guest.CheckFilters(cat, []string{name}, srcs)
	rs, _ := egress.Parse(nil, srcs)
	for _, h := range rs.Hidden() {
		if h.By.Origin == egress.FeatureOrigin(name) {
			hides = append(hides, h.String())
		}
	}
	var names []string
	for _, g := range guest.FilterGroups(map[string]*guest.Feature{name: f}) {
		names = append(names, g.Name)
	}
	uses := projectGroupUses(names)
	for _, n := range names {
		if d := uses[n].definers; len(d) > 0 {
			slices.Sort(d)
			errs = append(errs, fmt.Errorf("feature %s: filter: %s is a group of the rules of %s too: a name means the same everywhere, name one differently", name, n, strings.Join(d, ", ")))
		}
	}
	return hides, errors.Join(errs...)
}

// changedGroups are the groups (names) of the feature name that differ
// between its manifests old (nil: none) and b: new, changed or gone.
func changedGroups(name string, old, b []byte) []string {
	groups := func(m []byte) map[string]string {
		out := map[string]string{}
		if m == nil {
			return out
		}
		f, err := guest.ParseFeature(name, m)
		if err != nil {
			return out
		}
		for _, g := range guest.FilterGroups(map[string]*guest.Feature{name: f}) {
			out[g.Name] = strings.Join(g.Include, " ")
		}
		return out
	}
	o, n := groups(old), groups(b)
	var changed []string
	for k, v := range n {
		if w, ok := o[k]; !ok || w != v {
			changed = append(changed, k)
		}
	}
	for k := range o {
		if _, ok := n[k]; !ok {
			changed = append(changed, k)
		}
	}
	slices.Sort(changed)
	return changed
}

// familyDistros names the Linuxes of fam setup offers.
func familyDistros(fam guest.Family) string {
	var ns []string
	for _, d := range allDistros() {
		if distroFamily(d.Name) == fam.Name {
			ns = append(ns, d.Name)
		}
	}
	return strings.Join(ns, " ")
}

func installsNothing(f *guest.Feature) bool {
	if len(f.Sources) > 0 {
		return false
	}
	for _, s := range f.Script {
		if strings.TrimSpace(s) != "" {
			return false
		}
	}
	for _, ps := range f.Packages {
		if len(ps) > 0 {
			return false
		}
	}
	return true
}

// rmFeature removes the user's feature name after asking, naming the
// projects whose settings still have it (they fail to start until setup
// takes it out).
func rmFeature(ctx context.Context, dir, name string, builtin map[string]*guest.Feature) error {
	if err := ownFeature(name, "removed", builtin); err != nil {
		return err
	}
	path := userFeatureFile(dir, name)
	if _, err := os.Lstat(path); err != nil {
		return fmt.Errorf("you have no feature %s (%s)", name, path)
	}
	users := featureUsers(name)
	q := "remove your feature " + name + "?"
	if len(users) > 0 {
		q = fmt.Sprintf("%s has it in its settings: it fails to start until %s takes it out. Remove %s anyway?",
			strings.Join(users, ", "), ui.Cyan("vmchamp setup"), name)
		if len(users) > 1 {
			q = strings.Replace(q, " has it ", " have it ", 1)
			q = strings.Replace(q, ": it fails ", ": they fail ", 1)
		}
	}
	if !ui.Interactive() {
		return fmt.Errorf("removing %s asks first, and there is no terminal to ask: remove %s yourself", name, path)
	}
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, false)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("kept", name)
		return nil
	}
	old, _ := os.ReadFile(path)
	if err := os.Remove(path); err != nil {
		return err
	}
	fmt.Println("removed", name)
	for _, l := range groupChangeInfo(changedGroups(name, old, nil), "is gone") {
		ui.Warn(os.Stdout, "%s", l)
	}
	return nil
}

// featureUsers are the projects (their dir, or scratch NAME) whose saved
// settings name the feature n.
func featureUsers(n string) []string {
	var users []string
	for _, sn := range savedNames() {
		b, err := os.ReadFile(sn.path)
		if err != nil {
			continue
		}
		for l := range strings.Lines(string(b)) {
			v, ok := strings.CutPrefix(strings.TrimSpace(l), "features=")
			if !ok {
				continue
			}
			fs, _ := settings.ParseFeatures(v)
			if slices.Contains(fs, n) {
				who := sn.owner
				if who == "scratch" {
					who = "scratch " + sn.name
				}
				users = append(users, who)
			}
		}
	}
	slices.Sort(users)
	return slices.Compact(users)
}

// featureTemplate is a new feature's file: a short manifest that
// works as it is, with the keys one usually needs. vmchamp help
// features has the rest.
func featureTemplate(name string) string {
	return strings.ReplaceAll(featureTemplateText, "NAME", name)
}

const featureTemplateText = `# Your feature NAME. Change it, then try it on each Linux:
#   vmchamp features test NAME
# Every key, with examples: vmchamp help features

# One line, shown by vmchamp setup and vmchamp features.
summary = "TODO: what NAME installs"

# Optional: systemd services to enable and start.
# services = ["example"]

# The packages, by the distro's names, for each family of Linux.
[packages]
debian = ["tree"]  # Debian and Ubuntu
fedora = ["tree"]
rhel = ["tree"]    # AlmaLinux
arch = ["tree"]    # Arch Linux and CachyOS

# Optional: a script, run as root after the packages.
# [script]
# default = """
# echo ok > /etc/NAME.conf
# """
`
