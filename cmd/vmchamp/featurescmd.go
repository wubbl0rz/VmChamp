package main

// vmchamp features: list, and new/edit/delete/test of the user's own
// features (featuretest.go). add and rm are in featuresproject.go.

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

var featuresCommands = []string{"add", "rm", "new", "edit", "delete", "test"}

type featuresOpts struct {
	names, vm, container, all, yes *bool
	distro, from, machine          *string
}

func featuresFlags() (*flag.FlagSet, featuresOpts) {
	fl := newFlags("features")
	var o featuresOpts
	o.names = fl.Bool("names", false, "print only the names, one per line")
	o.from = fl.String("from", "", "new: start from a copy of `FEATURE`")
	o.container = fl.Bool("container", false, "test: test in containers (default)")
	o.vm = fl.Bool("vm", false, "test: test in VMs")
	o.all = fl.Bool("all", false, "test: test in containers and VMs")
	o.distro = fl.String("distro", "", "test: test on these Linuxes, comma-separated, or all; default: "+
		strings.Join(defaultTestDistros(), ","))
	o.yes = fl.Bool("yes", false, "delete: do not ask")
	fl.BoolVar(o.yes, "y", false, "") // -y: hidden, help shows it by --yes
	o.machine = machineFlag(fl)
	return fl, o
}

// features is vmchamp features [add|rm [-m NAME|DIR] FEATURE...] or
// [new|edit|delete|test NAME].
func features(ctx context.Context, args []string) error {
	fl, o := featuresFlags()
	pos := parseInterspersed(fl, args)
	if len(pos) == 0 {
		if *o.vm || *o.container || *o.all || *o.distro != "" {
			commandError(fl.Name(), "--vm, --container, --all and --distro are test's: vmchamp features test <name>")
		}
		if *o.from != "" {
			commandError(fl.Name(), "--from is new's: vmchamp features new <name> --from <feature>")
		}
		if *o.machine != "" {
			commandError(fl.Name(), "-m is add's and rm's: the list marks the features of this directory")
		}
		return listFeatures(os.Stdout, *o.names)
	}
	sub := pos[0]
	if !slices.Contains(featuresCommands, sub) {
		commandError(fl.Name(), "unknown %q: one of %s, or none to list them", sub, strings.Join(featuresCommands, ", "))
	}
	if *o.names || (sub != "test" && (*o.vm || *o.container || *o.all || *o.distro != "")) || (sub != "new" && *o.from != "") {
		commandError(fl.Name(), "options are test's (--from new's, --names the list's)")
	}
	if *o.yes && sub != "delete" {
		commandError(fl.Name(), "--yes is delete's: vmchamp features delete <name> --yes")
	}
	if sub == "add" || sub == "rm" {
		if len(pos) < 2 {
			commandError(fl.Name(), "which feature? As in: vmchamp features %s docker", sub)
		}
		return featuresChange(ctx, sub, *o.machine, pos[1:])
	}
	if *o.machine != "" {
		commandError(fl.Name(), "-m is add's and rm's: features %s is the same for every project", sub)
	}
	if len(pos) != 2 {
		commandError(fl.Name(), "features %s takes one name", sub)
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
		return newFeature(os.Stdout, dir, name, *o.from, b)
	case "edit":
		return editFeature(ctx, dir, name, b)
	case "delete":
		return deleteFeature(ctx, dir, name, b, *o.yes)
	}
	return testFeature(ctx, name, o)
}

func userFeatureFile(dir, name string) string { return filepath.Join(dir, name+guest.Ext) }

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

// featureRequires shows where f fits: "vm", "vm; debian,fedora", "any".
func featureRequires(f *guest.Feature) string {
	if t := f.Requires.Text(); t != "" {
		return t
	}
	return "any"
}

// listFeatures prints all features with families, requires and summary,
// marking the current project's; names prints only the names.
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
		fmt.Fprintln(w) // a block of its own, as with a project
	case len(used) == 0:
		fmt.Fprintf(w, "\n%s has no features %s %s\n", pname, ui.Dim("·"), ui.Cyan("vmchamp features add NAME"))
	default:
		fmt.Fprintf(w, "\n%s %s's %s %s\n", ui.Cyan("*"), pname, ui.Dim("·"), ui.Cyan("vmchamp features add|rm NAME"))
	}
	for _, n := range used {
		if cat[n] == nil {
			// The user's own, deleted since: start fails until it is removed.
			ui.Warn(w, "%s has %s, which is not there any more · %s", pname, n, ui.Cyan("vmchamp features rm "+n))
		}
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

// projectFeatureNames returns the current project's features and name; ""
// if it has no settings.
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

// ownFeature checks that name is valid and not a built-in.
func ownFeature(name, verb string, builtin map[string]*guest.Feature) error {
	if !guest.ValidName(name) {
		return fmt.Errorf("%q is no feature name: lower case letters, digits, . _ + -", name)
	}
	if _, ok := builtin[name]; ok {
		return fmt.Errorf("%s is a built-in feature: it cannot be %s; %s makes one of your own", name, verb, ui.Cyan("vmchamp features new <name>"))
	}
	return nil
}

// newFeature creates the user's feature from featureTemplate, or as a copy
// of from, and checks it. It opens no editor, terminal or not: features
// edit does.
func newFeature(w io.Writer, dir, name, from string, builtin map[string]*guest.Feature) error {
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
	groupsFile, err := project.GroupsFile()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "made feature %s %s\n", name, ui.Dim("· "+tildeHome(path, homeDir())))
	edit := ui.Cyan("vmchamp features edit " + name)
	// No project has it yet: what a broken one costs does not matter.
	if _, err := readFeature(w, path, name, nil, []byte(text), builtin, groupsFile); err != nil {
		return fmt.Errorf("%s does not read: %v; change it: %s", path, err, edit)
	}
	ui.Hint(w, "change it with %s or any editor, then %s tries it", edit, ui.Cyan("vmchamp features test "+name))
	return nil
}

// featureCopy is from's manifest (built-in first) with a first line saying
// where it came from.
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

// editFeatureFile opens path in $VISUAL/$EDITOR (else vi), then checks the
// feature and its filter. Emptied, it is featureTemplate again, in the
// editor again with resetLines on top (taken out after). On an error it offers the editor again when there
// is a terminal; warnings and projects using changed groups are only shown.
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
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if emptied(string(b)) {
			// Emptied: the template again, with resetLines on top.
			if err := os.WriteFile(path, []byte(resetLines+featureTemplate(name)), 0o600); err != nil {
				return err
			}
			sayReset(w, "feature "+name)
			continue
		}
		if s := withoutNotes(string(b)); s != string(b) {
			b = []byte(s)
			if err := os.WriteFile(path, b, 0o600); err != nil {
				return err
			}
		}
		cost, err := readFeature(w, path, name, old, b, builtin, groupsFile)
		if err == nil {
			fmt.Fprintf(w, "%s saved: %s tries it, %s gives it to the project\n", name, ui.Cyan("vmchamp features test "+name), ui.Cyan("vmchamp features add "+name))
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

// readFeature checks the feature name in path (its text b, old before) and
// its filter. If it reads, it shows the warnings and what a change of its
// groups means; else it returns the error and what it costs.
func readFeature(w io.Writer, path, name string, old, b []byte, builtin map[string]*guest.Feature, groupsFile string) (cost string, err error) {
	cost = "projects with " + name + " fail to start until it does"
	warns, err := checkFeature(name, b, builtin)
	var hides []string
	if err == nil {
		if hides, err = checkFeatureFilter(name, b, builtin, filepath.Dir(path), groupsFile); err != nil {
			cost = "a running machine keeps the features' groups of the last time all read; one started now has none of its groups (rules with them are broken) until it does"
		}
	}
	if err != nil {
		return cost, err
	}
	for _, m := range warns {
		ui.Warn(w, "%s", m)
	}
	for _, h := range hides {
		ui.Warn(w, "%s", h)
	}
	for _, l := range groupChangeInfo(changedGroups(name, old, b), "changed") {
		ui.Hint(w, "%s", l)
	}
	return "", nil
}

// checkFeature errors if the manifest does not parse or is too large; else it
// returns warnings (missing family entry, no summary, nothing to install, groups).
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

// checkFeatureFilter checks name's groups and suggestions against every level
// of groups (vmchamp's, global, every feature's, the projects' rules files).
// A group name means the same everywhere: one the user defines twice is an
// error, as is a suggestion that does not parse. Hiding one of vmchamp's
// groups is allowed; hides lists those as warnings.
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
	return hides, errors.Join(errs...)
}

// changedGroups are name's groups that are new, changed or gone between old
// (nil: none) and b.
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

// familyDistros names the distros of fam that setup offers.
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

// deleteFeature asks, naming the projects still using it: they fail to start
// until features rm takes it out.
func deleteFeature(ctx context.Context, dir, name string, builtin map[string]*guest.Feature, yes bool) error {
	if _, ok := builtin[name]; ok {
		// They meant: out of the project.
		return fmt.Errorf("%s is a built-in feature: it cannot be deleted; %s takes it out of the project", name, ui.Cyan("vmchamp features rm "+name))
	}
	if err := ownFeature(name, "deleted", builtin); err != nil {
		return err
	}
	path := userFeatureFile(dir, name)
	if _, err := os.Lstat(path); err != nil {
		return fmt.Errorf("you have no feature %s (%s)", name, path)
	}
	users := featureUsers(name)
	q := "delete your feature " + name + "?"
	if len(users) > 0 {
		q = fmt.Sprintf("%s has it in its settings: it fails to start until %s takes it out. Delete %s anyway?",
			strings.Join(users, ", "), ui.Cyan("vmchamp features rm "+name), name)
		if len(users) > 1 {
			q = strings.Replace(q, " has it ", " have it ", 1)
			q = strings.Replace(q, ": it fails ", ": they fail ", 1)
		}
	}
	ok := yes
	if !yes {
		if !canAsk() {
			return wouldAsk(q, "--yes")
		}
		var err error
		if ok, err = ui.Confirm(ctx, stdin, os.Stdout, q, false); err != nil {
			return err
		}
	}
	if !ok {
		fmt.Println("kept", name)
		return nil
	}
	old, _ := os.ReadFile(path)
	if err := os.Remove(path); err != nil {
		return err
	}
	fmt.Println("deleted", name)
	for _, l := range groupChangeInfo(changedGroups(name, old, nil), "is gone") {
		ui.Warn(os.Stdout, "%s", l)
	}
	return nil
}

// featureUsers are the projects (dir, or scratch NAME) whose settings name n.
func featureUsers(n string) []string {
	var users []string
	for _, sn := range savedNames() {
		b, err := os.ReadFile(sn.path)
		if err != nil {
			continue
		}
		fs, _ := settings.ParseFeatures(settings.Peek(b, "features"))
		if slices.Contains(fs, n) {
			who := sn.owner
			if who == "scratch" {
				who = "scratch " + sn.name
			}
			users = append(users, who)
		}
	}
	slices.Sort(users)
	return slices.Compact(users)
}

// featureTemplate is a short manifest that works as is; guide/features.md has
// the rest.
func featureTemplate(name string) string {
	return strings.ReplaceAll(featureTemplateText, "NAME", name)
}

const featureTemplateText = `# Your feature NAME. Change it, then try it on each Linux:
#   vmchamp features test NAME
# Every key: https://github.com/wubbl0rz/VmChamp/blob/master/guide/features.md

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

# A script gets VMCHAMP_FAMILY (debian ubuntu fedora rhel arch),
# VMCHAMP_PKG (apt dnf pacman), VMCHAMP_KIND (vm container),
# VMCHAMP_USER, ID and VERSION_ID.
# Optional: a script, run as root after the packages.
# [script]
# default = """
# echo ok > /etc/NAME.conf
# """
`
