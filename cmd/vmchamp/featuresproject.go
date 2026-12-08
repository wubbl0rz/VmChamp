package main

// vmchamp features add and rm: a project's features, in its settings
// (features=), as setup's form sets them: known features only, that fit
// the machine (settings.SaveMisfit). The next start applies them: a
// machine of other features is outdated (replaceReasons), start asks to
// replace it.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// featureCatalog is every feature there is: the built-in ones and the
// user's that read.
func featureCatalog() (map[string]*guest.Feature, error) {
	b, err := guest.Builtin()
	if err != nil {
		return nil, err
	}
	dir, err := project.FeaturesDir()
	if err != nil {
		return nil, err
	}
	u, _ := guest.LoadUserFeatures(dir, b)
	return guest.CatalogWith(b, u), nil
}

// featuresTarget splits the arguments of features add or rm into the
// machine they name ("" for the current directory) and the features:
// with more than one, a first that is no feature (cat) names the
// machine.
func featuresTarget(args []string, cat map[string]*guest.Feature) (string, []string) {
	if len(args) > 1 {
		if _, ok := cat[args[0]]; !ok {
			return args[0], args[1:]
		}
	}
	return "", args
}

// featuresChange is vmchamp features add|rm [NAME | DIR] FEATURE...
func featuresChange(ctx context.Context, sub string, args []string) error {
	cat, err := featureCatalog()
	if err != nil {
		return err
	}
	tgt, names := featuresTarget(args, cat)
	p, err := target(ctx, tgt)
	if err != nil {
		return err
	}
	engine.SetLockOwner("features " + p.Name)
	h := settings.Host{}
	if h.Features, err = settings.FeatureChoices(); err != nil {
		// A broken feature of the user's: not offered, said.
		ui.Warn(os.Stdout, "your features: %v", err)
	}
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(path)
	if err != nil {
		return err
	}
	if s != nil && s.OnEngine() && engine.HasEngine() {
		// As start: what the machine's engine is (rootless Podman).
		h.Engine = true
		h.SetEngineCaps(ctx)
	}
	changed, err := changeFeatures(os.Stdout, p, s, h, cat, sub == "add", names)
	if err != nil || !changed {
		return err
	}
	if err := saveSettings(p, s); err != nil {
		return err
	}
	if sub == "add" {
		// A rules file made before has not their suggestions.
		for _, l := range featureRulesInfo(p, names) {
			fmt.Fprintln(os.Stdout, l)
		}
	}
	m, _ := ownVM(ctx, p, io.Discard)
	fmt.Fprintf(os.Stdout, "the next start applies them %s %s\n", ui.Dim("·"), ui.Cyan(appliesBy(m, []string{"features"}, resize{})))
	return nil
}

// changeFeatures adds the features names to s's (add) or takes them
// out, as p's, and says so on w; nil s: p has no settings yet. A name
// not there to add (cat) is an error, and so is a set that does not fit
// the machine (settings.SaveMisfit, as setup refuses it); one that is
// there already, or not there to take out, is said: changed is whether
// s changed.
func changeFeatures(w io.Writer, p *project.Project, s *settings.Settings, h settings.Host, cat map[string]*guest.Feature, add bool, names []string) (changed bool, err error) {
	if s == nil {
		return false, fmt.Errorf("%s has no settings yet: %s first", p.Name, ui.Cyan(setupCommand(p)))
	}
	have := s.FeatureNames()
	var done, noop []string
	for _, n := range names {
		switch _, known := cat[n]; {
		case add && !known:
			return false, fmt.Errorf("no feature %s: %s lists them", n, ui.Cyan("vmchamp features"))
		case slices.Contains(have, n) == add, slices.Contains(done, n):
			noop = append(noop, n)
		case add:
			have = append(have, n)
			done = append(done, n)
		default:
			have = slices.DeleteFunc(have, func(f string) bool { return f == n })
			done = append(done, n)
		}
	}
	slices.Sort(have)
	try := *s
	try.Features = strings.Join(have, ",")
	if len(done) > 0 {
		if err := try.SaveMisfit(h); err != nil {
			return false, err
		}
	}
	for _, n := range slices.Compact(noop) {
		if add {
			fmt.Fprintf(w, "%s has %s already\n", p.Name, n)
		} else {
			fmt.Fprintf(w, "%s has no feature %s\n", p.Name, n)
		}
	}
	if len(done) == 0 {
		return false, nil
	}
	s.Features = try.Features
	verb := "added"
	if !add {
		verb = "removed"
	}
	now := strings.Join(have, ", ")
	if now == "" {
		now = "none"
	}
	fmt.Fprintf(w, "%s  %s %s %s features: %s\n", ui.Bold(p.Name), verb, strings.Join(done, ", "), ui.Dim("·"), now)
	return true, nil
}

// featuresComplete writes the candidates for the last of words, the
// words after vmchamp features: the subcommands, then by each its
// options and names: add the features p has not yet that fit it, rm
// p's, edit and delete the user's own, test and new --from all (add and
// rm: a machine first too).
func featuresComplete(ctx context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	fl, _ := featuresFlags()
	takesValue := func(a string) bool {
		f := fl.Lookup(strings.TrimLeft(a, "-"))
		return strings.HasPrefix(a, "-") && !strings.Contains(a, "=") && f != nil && !isBool(f)
	}
	var pos []string
	for j := 0; j < len(prev); j++ {
		switch a := prev[j]; {
		case takesValue(a):
			j++
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	if len(prev) > 0 && takesValue(prev[len(prev)-1]) {
		switch strings.TrimLeft(prev[len(prev)-1], "-") {
		case "from":
			cs = featureCands()
		case "distro":
			for _, d := range distroValues() {
				cs = append(cs, cand{d, ""})
			}
		}
		return
	}
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	if strings.HasPrefix(cur, "-") {
		for _, n := range featuresFlagNames(sub) {
			_, usage := flag.UnquoteUsage(fl.Lookup(n))
			if _, after, ok := strings.Cut(usage, ": "); ok {
				usage = after // "test: test in VMs"
			}
			cs = append(cs, cand{"--" + n, compOneLine(usage)})
		}
		cs = append(cs, cand{"--help", "show help"})
		return
	}
	if len(pos) == 0 {
		for _, s := range featuresCommands {
			cs = append(cs, cand{s, featuresSubDescs[s]})
		}
		return
	}
	rest := pos[1:]
	switch sub {
	case "add", "rm":
		cat, err := featureCatalog()
		if err != nil {
			return
		}
		machine := ""
		if len(rest) > 0 {
			if _, ok := cat[rest[0]]; !ok {
				machine, rest = rest[0], rest[1:]
			}
		}
		cs = projectFeatureCands(ctx, machine, sub == "add", cat)
		cs = slices.DeleteFunc(cs, func(c cand) bool { return slices.Contains(rest, c.word) })
		if machine == "" && len(rest) == 0 && !slices.ContainsFunc(cs, func(c cand) bool { return strings.HasPrefix(c.word, cur) }) {
			// As filter rm: the machine where no feature fits.
			for _, c := range machineCands(ctx, false) {
				cs = append(cs, cand{c.word, "machine: " + c.desc})
			}
		}
	case "edit", "delete":
		if len(rest) == 0 {
			cs = slices.DeleteFunc(featureCands(), func(c cand) bool { return !strings.HasPrefix(c.desc, "yours") })
		}
	case "test":
		if len(rest) == 0 {
			cs = featureCands()
		}
	}
}

// featuresFlagNames are the options of features sub ("": the list's).
func featuresFlagNames(sub string) []string {
	switch sub {
	case "":
		return []string{"names"}
	case "new":
		return []string{"from"}
	case "test":
		return []string{"container", "vm", "all", "distro"}
	}
	return nil
}

// projectFeatureCands are, for completion, the features the project
// machine names ("": the current directory's) can take that it has not
// (add: those that fit its machine, settings.Settings.FeatureMisfit), or
// those it has; each with its summary.
func projectFeatureCands(ctx context.Context, machine string, add bool, cat map[string]*guest.Feature) []cand {
	p := completeProject(ctx, machine)
	if p == nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return nil
	}
	have, of := s.FeatureNames(), guest.CatalogLookup(cat)
	var cs []cand
	for _, c := range featureCands() {
		if slices.Contains(have, c.word) != add {
			if add {
				// Only c.word's fit counts: what it needs can be
				// added with it.
				try := *s
				try.Features = strings.Join(slices.Sorted(slices.Values(append(slices.Clone(have), c.word))), ",")
				m := try.Machine()
				clash := slices.ContainsFunc(m.Features, func(n string) bool {
					r, _ := of(n)
					return r.Clash(m) != ""
				})
				if r, _ := of(c.word); clash || r.Possible(m, of) != "" {
					continue
				}
			}
			cs = append(cs, c)
		}
	}
	if !add {
		// One s has that is not there any more (a feature of the user's
		// deleted since): to take it out.
		for _, n := range have {
			if _, ok := cat[n]; !ok {
				cs = append(cs, cand{n, "not found: deleted since"})
			}
		}
	}
	return cs
}
