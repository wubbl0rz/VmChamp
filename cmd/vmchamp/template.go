package main

// Setup templates (settings.Template): vmchamp setup --save NAME writes the
// settings and network rules of a project as one, --from NAME (setup,
// start, scratch) starts a project from it.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// startFrom is the template of start --from (scratch's too): only a
// machine without settings takes one (ensureSettings); nil: none.
var startFrom *settings.Template

// fromUsage is --from's description.
const fromUsage = "take the settings of the template `NAME`"

// checkFromValue ends with the list of templates when --from comes without
// a name.
func checkFromValue(cmd string, args []string) {
	args = beforeDash(args)
	if slices.ContainsFunc(args, isHelp) {
		return
	}
	for i, a := range args {
		if (a == "--from" || a == "-from") && (i+1 == len(args) || strings.HasPrefix(args[i+1], "-") || pairRe.MatchString(args[i+1])) ||
			a == "--from=" || a == "-from=" {
			noTemplate(cmd, "--from needs the name of a template")
		}
	}
}

// loadFrom is the template --from names, nil for "". An unknown name lists
// those there are and ends with exit code 2.
func loadFrom(cmd, name string) (*settings.Template, error) {
	if name == "" {
		return nil, nil
	}
	t, err := settings.LoadTemplate(name)
	if errors.Is(err, settings.ErrNoTemplate) {
		noTemplate(cmd, fmt.Sprintf("no template %q", name))
	}
	return t, err
}

// noTemplate prints what and the templates there are, and exits with 2.
func noTemplate(cmd, what string) {
	w := os.Stderr
	ui.Problem(w, ui.KindError, what, "")
	ts, errs := settings.Templates()
	h := settings.DetectHost()
	h.Git = true // whether it fits the project shows when it is used
	var rows [][]string
	var unfit []string // why, below the table: a cell cuts it
	own := false
	for _, t := range ts {
		own = own || t.Path != ""
		get := func(k string) string {
			v, _ := t.Value(k)
			if v == "" {
				return ui.Dim("-")
			}
			return v
		}
		about := t.Summary
		if _, err := fromTemplate(t, settings.Defaults(h), h, nil); err != nil {
			unfit = append(unfit, t.Name+" does not fit this host: "+strings.TrimPrefix(err.Error(), "template "+t.Name+": "))
			about = ui.Yellow("not here") + ui.Aside(t.Summary)
		}
		rows = append(rows, []string{t.Name, get("backend"), get("distro"), get("network"), rulesCell(t), get("features"), about})
	}
	ui.Table(w, []string{"template", "backend", "linux", "network", "rules", "features", "about"}, rows, 4)
	for _, err := range errs {
		ui.Warn(w, "%v", err)
	}
	for _, why := range unfit {
		ui.Hint(w, "%s", why)
	}
	if dir, err := project.TemplatesDir(); err == nil && own {
		ui.Hint(w, "yours are files in %s: delete one to remove it", tildeHome(dir, homeDir()))
	}
	ui.Problem(w, ui.KindHint, "a project makes one of its settings and rules", "vmchamp setup --save NAME")
	os.Exit(failCode(2))
}

// rulesCell is how many rules t has, for the list.
func rulesCell(t *settings.Template) string {
	if t.Rules == "" {
		return ui.Dim("-")
	}
	return fmt.Sprint(rulesIn(t))
}

// rulesIn counts the rule lines of t.
func rulesIn(t *settings.Template) int {
	n := 0
	for l := range strings.Lines(t.Rules) {
		if l, _, _ = strings.Cut(l, "#"); strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// templateSays is what t gives a machine on the network, for before the
// save and after: "network filtered, 3 rules". network is the settings'.
func templateSays(t *settings.Template, network string) string {
	n := rulesIn(t)
	if n == 0 {
		return "network " + network
	}
	return fmt.Sprintf("network %s, %d %s", network, n, plural(n, "rule"))
}

// fromTemplate is cur with the settings of t and over them pairs
// (KEY=VALUE) on h; an error when they do not fit here. cur's name stays.
func fromTemplate(t *settings.Template, cur settings.Settings, h settings.Host, pairs []string) (settings.Settings, error) {
	s := cur
	apply := func(pairs []string) error {
		s = cur
		over := slices.DeleteFunc(slices.Clone(pairs), func(a string) bool { return strings.HasPrefix(a, "name=") })
		if _, err := setPairs(&s, h, t.Pairs(over), cur.Name, false, func(string) string { return "" }); err != nil {
			return err
		}
		return s.SaveMisfit(h)
	}
	err := apply(pairs)
	if b, _ := t.Value("backend"); err != nil && pairValue(pairs, "backend") == "" && b == engine.BackendVM && !h.VMs {
		err = errors.New("backend: it needs a vm, not on this host: " + h.NoVMs)
	}
	if err == nil {
		return s, checkTemplateRules(t, &s)
	}
	return cur, fmt.Errorf("template %s: %w%s", t.Name, err, templateFix(h, err, pairs, func(p []string) bool { return apply(p) == nil }))
}

// templateFix names the KEY=VALUE that makes t fit h, if one does (works
// tells), to go behind the error; "" else.
func templateFix(h settings.Host, err error, pairs []string, works func([]string) bool) string {
	key, _, _ := strings.Cut(err.Error(), ":")
	if pairValue(pairs, key) != "" {
		return "" // the user's own
	}
	var fix string
	switch key {
	case "clone":
		fix = "clone=false"
	case "backend":
		fix = "backend=" + settings.DefaultBackend(h)
	case "cpus":
		fix = fmt.Sprintf("cpus=%d", h.CPUs)
	case "memory":
		fix = fmt.Sprintf("memory=%dM", settings.MemCap(h))
	default:
		return ""
	}
	if !works(append(slices.Clone(pairs), fix)) {
		return ""
	}
	return " (it fits with " + fix + ")"
}

// checkTemplateRules reads the rules of t with the groups there are here:
// one that does not read, or whose group is gone, is an error.
func checkTemplateRules(t *settings.Template, s *settings.Settings) error {
	if t.Rules == "" {
		return nil
	}
	if err := rulesError([]byte(t.Rules), hostGroupSources(s.Linux())); err != nil {
		return fmt.Errorf("template %s: rules: %w", t.Name, err)
	}
	return nil
}

// rulesError is the first rule of the rules file data that cannot be used.
func rulesError(data []byte, srcs []egress.GroupSource) error {
	rs, errs := egress.Parse(data, srcs)
	for _, err := range errs {
		if lineOf(err) > 0 {
			return err
		}
	}
	for _, r := range rs.List() {
		if why := r.Broken(); why != "" {
			return fmt.Errorf("line %d: %s: %s", r.Line, r.Text, why)
		}
	}
	return nil
}

// keepsRules tells whether p has a rules file, which stays as it is, that
// lacks a rule of t.
func keepsRules(p *project.Project, t *settings.Template) (bool, error) {
	_, b, err := readRulesFile(p)
	if err != nil || b == nil {
		return false, err
	}
	srcs := ruleSources(p)
	have := map[string]bool{}
	rs, _ := egress.Parse(b, srcs)
	for _, r := range rs.List() {
		have[r.Key()] = true
	}
	rs, _ = egress.Parse([]byte(t.Rules), srcs)
	return slices.ContainsFunc(rs.List(), func(r egress.Rule) bool { return !have[r.Key()] }), nil
}

// addTemplateRules writes the rules of t as p's rules file. One that is
// there stays as it is, with a hint when it lacks some.
func addTemplateRules(p *project.Project, t *settings.Template) error {
	n := rulesIn(t)
	if n == 0 {
		return nil
	}
	path, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	if b != nil {
		if keeps, err := keepsRules(p, t); err != nil || !keeps {
			return err
		}
		where := "vmchamp has them"
		if t.Path != "" {
			where = tildeHome(t.Path, homeDir()) + " has them"
		}
		ui.Problem(os.Stdout, ui.KindHint, fmt.Sprintf("%s keeps its own network rules, those of the template are not added", p.Name),
			"vmchamp filter add"+hereOpt(p)+" RULE · "+where)
		return nil
	}
	if err := writeRules(path, []byte(rulesTemplate(p)+"\n# From the template "+t.Name+".\n"+strings.TrimSuffix(t.Rules, "\n")+"\n")); err != nil {
		return err
	}
	fmt.Printf("added %d %s from template %s%s\n", n, plural(n, "rule"), t.Name, " "+ui.Dim("·")+" "+ui.Cyan("vmchamp filter"+hereOpt(p))+ui.Dim(" lists them"))
	return nil
}

// ownRules are the lines of p's rules file b for a template: without what
// vmchamp wrote into a new one and the rules allowed until the stop.
func ownRules(p *project.Project, b []byte) string {
	b, _ = asks.StripUntilStop(b)
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	made := strings.Split(rulesTemplate(p), "\n")
	if lines[0] == made[0] {
		// The whole head up to its last line there is now too: an older
		// vmchamp's lists other groups. Comments after it are the user's.
		end := slices.IndexFunc(lines, func(l string) bool { return !strings.HasPrefix(l, "#") })
		if end < 0 {
			end = len(lines)
		}
		last := 0
		for i, l := range lines[:end] {
			if slices.Contains(made, l) {
				last = i
			}
		}
		lines = lines[last+1:]
	}
	lines = slices.DeleteFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "# From the template ") || strings.HasPrefix(l, "#") && slices.Contains(made, l)
	})
	text := strings.Trim(strings.Join(lines, "\n"), "\n")
	if text == "" {
		return ""
	}
	return text + "\n"
}

// saveTemplate is setup --save: p's settings and rules as the template
// name. yes: one that is there is replaced without asking.
func saveTemplate(ctx context.Context, p *project.Project, name string, yes bool) error {
	switch {
	case !project.ValidName(name):
		commandError("setup", "%q is no name for a template: lowercase letters, digits, - and _, at most 32", name)
	case settings.ShippedTemplate(name):
		return fmt.Errorf("%s is a template of vmchamp: name yours otherwise", name)
	}
	s, err := settingsOf(p)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("%s has no settings yet: %s", p.Name, ui.Cyan(setupCommand(p)))
	}
	_, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	rules := ownRules(p, b)
	if err := rulesError([]byte(rules), ruleSources(p)); err != nil {
		return fmt.Errorf("the network rules of %s have errors: %s", p.Name, ui.Cyan("vmchamp filter"+hereOpt(p)))
	}
	dir, err := project.TemplatesDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name+settings.TemplateExt)
	summary := "settings of " + p.Name
	if _, err := os.Lstat(path); err == nil {
		if !yes {
			if !canAsk() {
				return fmt.Errorf("the template %s is there already, and no terminal to ask: %s", name,
					ui.Cyan("vmchamp setup"+hereOpt(p)+" --save "+name+" --yes")+" · replaces it")
			}
			ok, err := ui.Confirm(ctx, stdin, os.Stdout, "The template "+name+" is there already. Replace it?", false)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Println("nothing saved")
				return nil
			}
		}
		if old, err := settings.LoadTemplate(name); err == nil && old.Summary != "" {
			summary = old.Summary // the user's own words, maybe
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	t := settings.NewTemplate(name, summary, s, rules)
	// What it cannot read back must not be written.
	if _, err := settings.ParseTemplate(name, t.Format()); err != nil {
		return fmt.Errorf("the settings of %s make no template: %w", p.Name, err)
	}
	if err := checkTemplateRules(t, s); err != nil {
		return err
	}
	to := path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		to = real // a dotfiles repo's: the link stays
	}
	if err := fsutil.WriteFile(to, t.Format(), 0o600); err != nil {
		return err
	}
	fmt.Printf("saved template %s%s%s\n", name, ui.Aside(templateSays(t, s.Network)), ui.Aside(tildeHome(path, homeDir())))
	if out := leftOut(p, s); len(out) > 0 {
		ui.Hint(os.Stdout, "not in the template, as they are of this project or host: %s", strings.Join(out, ", "))
	}
	return nil
}

// leftOut are the things p has that a template does not take.
func leftOut(p *project.Project, s *settings.Settings) []string {
	var out []string
	for _, x := range []struct {
		has  bool
		what string
	}{
		{s.Mounts != "", "mounts"},
		{s.Devices != "", "devices"},
		{len(s.SSHKeys) > 0 || s.AuthSSH(), "ssh keys"},
		{customState(p) != "empty", "custom setup"},
	} {
		if x.has {
			out = append(out, x.what)
		}
	}
	return out
}

// templateCands are the templates for completion, with their summaries;
// own: only the user's (--save).
func templateCands(own bool) []cand {
	ts, _ := settings.Templates()
	var cs []cand
	for _, t := range ts {
		if own && t.Path == "" {
			continue
		}
		cs = append(cs, cand{t.Name, t.Summary})
	}
	return cs
}

// templateComplete writes the candidates when the last of words is the
// value of --from or --save; done: it was.
func templateComplete(words []string) (cs []cand, done bool) {
	if len(words) < 2 {
		return nil, false
	}
	switch words[len(words)-2] {
	case "--from":
		return templateCands(false), true
	case "--save":
		return templateCands(true), true
	}
	return nil, false
}
