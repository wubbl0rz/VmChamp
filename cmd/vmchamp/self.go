package main

// vmchamp self: vmchamp itself and what it keeps on this host, beside
// the projects: self status (the host part status had), self upgrade
// (selfupgrade.go), self config (configcmd.go), rebuild, repair and
// uninstall.

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// selfCmd is a command of vmchamp self.
type selfCmd struct {
	name    string
	summary string
	run     func(context.Context, []string) error
	flags   func() *flag.FlagSet // its flag set, as run builds it
}

// selfCmds are vmchamp self's commands, in the order of its list.
var selfCmds = []selfCmd{
	{"status", "what vmchamp needs on this host and what runs here, with fixes", selfStatus,
		func() *flag.FlagSet { fl, _ := selfStatusFlags(); return fl }},
	{"upgrade", "the newest release in place of this one, checked by its signature", selfUpgrade,
		func() *flag.FlagSet { fl, _ := selfUpgradeFlags(); return fl }},
	{"config", "show or change vmchamp's own settings (the machine user)", runConfig,
		func() *flag.FlagSet { fl, _ := configFlags(); return fl }},
	{"rebuild", "the bases anew with fresh packages; each start then asks", selfRebuild,
		selfRebuildFlags},
	{"repair", "vmchamp's own parts set up anew, what older vmchamps left removed", selfRepair,
		func() *flag.FlagSet { fl, _ := selfRepairFlags(); return fl }},
	{"uninstall", "remove everything vmchamp keeps on this host, after asking", selfUninstall,
		func() *flag.FlagSet { fl, _, _, _ := selfUninstallFlags(); return fl }},
}

// selfComplete is the completion of vmchamp self (internal complete
// self WORD..., the last the word completed): its commands, then the
// command's options and their values; for config its keys and edit,
// then a key's values.
func selfComplete(_ context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	if len(prev) == 0 {
		if strings.HasPrefix(cur, "-") {
			cs = []cand{{"--help", "show help"}}
			return
		}
		for _, sc := range selfCmds {
			cs = append(cs, cand{sc.name, sc.summary})
		}
		return
	}
	i := slices.IndexFunc(selfCmds, func(c selfCmd) bool { return c.name == prev[0] })
	if i < 0 {
		return
	}
	fl := selfCmds[i].flags()
	takesValue := func(a string) bool {
		f := fl.Lookup(strings.TrimLeft(a, "-"))
		return strings.HasPrefix(a, "-") && !strings.Contains(a, "=") && f != nil && !isBool(f)
	}
	var pos []string
	for j := 1; j < len(prev); j++ {
		switch a := prev[j]; {
		case takesValue(a):
			j++
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	if last := prev[len(prev)-1]; len(prev) > 1 && takesValue(last) {
		switch strings.TrimLeft(last, "-") {
		case "unset":
			for _, k := range config.Keys {
				cs = append(cs, cand{k.Name, k.Description})
			}
		}
		return
	}
	if strings.HasPrefix(cur, "-") {
		fl.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" && !slices.Contains(prev, "--"+f.Name) {
				cs = append(cs, cand{"--" + f.Name, strings.Join(strings.Fields(f.Usage), " ")})
			}
		})
		cs = append(cs, cand{"--help", "show help"})
		return
	}
	if prev[0] == "rebuild" {
		// The Linux distros, each once.
		for _, d := range distroNames() {
			if !slices.Contains(pos, d) {
				cs = append(cs, cand{d, ""})
			}
		}
		return
	}
	if prev[0] != "config" || slices.ContainsFunc(prev, func(a string) bool { return strings.HasPrefix(a, "--unset") }) {
		return
	}
	switch len(pos) {
	case 0:
		cs = configCands()
	case 1:
		if k, err := config.Lookup(pos[0]); err == nil {
			for _, v := range k.Values {
				cs = append(cs, cand{v, ""})
			}
		}
	}
}

// self is vmchamp self <command>: alone (or --help) it lists the
// commands.
func self(ctx context.Context, args []string) error {
	args = helpFirst("self", args)
	if len(args) == 0 || isHelp(args[0]) {
		commandHelp(os.Stdout, "self", nil)
		return nil
	}
	i := slices.IndexFunc(selfCmds, func(c selfCmd) bool { return c.name == args[0] })
	if i < 0 {
		commandError("self", "unknown command %q, one of %s", args[0], strings.Join(selfNames(), ", "))
	}
	return selfCmds[i].run(ctx, args[1:])
}

func selfNames() []string {
	var names []string
	for _, c := range selfCmds {
		names = append(names, c.name)
	}
	return names
}

// init puts selfCmds into the page of self: its commands.
func init() {
	p := pages["self"]
	p.cmds, p.descs = nil, nil
	for _, c := range selfCmds {
		subFlags["self "+c.name] = c.flags
		p.cmds = append(p.cmds, c.name)
		p.descs = append(p.descs, c.summary)
	}
	pages["self"] = p
}

// selfStatusFlags returns the flag set of self status and its --verbose.
func selfStatusFlags() (fl *flag.FlagSet, verbose *bool) {
	fl = newFlags("self status")
	verbose = fl.Bool("verbose", false, "also what is fine, in sections: host, vm, engine, bases,\nmachines, disk")
	return fl, verbose
}

// selfStatus is vmchamp self status: every section of check at once,
// each with a timeout, printed by renderSelf: a header line, all fine or
// what is wrong as "warning:" or "error:" with the fix below (--verbose:
// also what is fine, in sections). It works outside a project too,
// changes nothing and exits 1 if something fails that vmchamp cannot
// work with.
func selfStatus(ctx context.Context, args []string) error {
	fl, verbose := selfStatusFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	var sp *ui.Spinner
	if ui.Live() {
		sp = ui.NewSpinner(os.Stdout)
		defer sp.Stop()
		sp.Set("checking the host")
	}
	sections, ms, err := selfSections(ctx, *verbose)
	if err != nil {
		return err
	}
	var tables selfTables
	if *verbose {
		tables = selfTablesOf(ms, time.Now())
	}
	if sp != nil {
		sp.Stop()
	}
	if fails := renderSelf(os.Stdout, sections, *verbose, tables); fails > 0 {
		os.Exit(1)
	}
	return nil
}

// selfSections runs check.Sections at once (runSections) on all the
// machines of every engine (ms) and the project of the current
// directory, if it has settings.
func selfSections(ctx context.Context, verbose bool) (sections []check.Section, ms []engine.Machine, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	e := &check.Env{Ctx: ctx, Home: home, Verbose: verbose}
	if p, s := hereProject(); p != nil {
		e.Project = p
		if s != nil {
			e.Backend = s.Backend
		}
	}
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, msErr, _ := installedMachines(mctx)
	cancel()
	e.Machines, e.MachinesErr = ms, msErr
	return runSections(e, check.Sections, sectionTimeout), ms, nil
}

// hereProject is the project of the current directory and its settings,
// nil if it has none saved (or the directory is none).
func hereProject() (*project.Project, *settings.Settings) {
	p, err := findProject(".")
	if err != nil {
		return nil, nil
	}
	path, err := p.SettingsFile()
	if err != nil || !project.IsFile(path) {
		return nil, nil
	}
	s, _ := settings.Load(path)
	// Its machine's engine, as for status, whatever DOCKER_HOST says.
	useSavedEngine(p)
	return p, s
}

// selfReport is what vmchamp unattended self status prints, as JSON.
type selfReport struct {
	Errors   int           `json:"errors"`   // items that fail: vmchamp cannot work so
	Warnings int           `json:"warnings"` // items that work, but something is off
	Sections []selfSection `json:"sections"`
}

type selfSection struct {
	Title string     `json:"title"`
	Items []selfItem `json:"items"`
}

type selfItem struct {
	Status string `json:"status"` // info, ok, warning or error
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	Hint   string `json:"hint,omitempty"`
	Brief  string `json:"brief,omitempty"`
}

// selfStatusWords are the JSON words of check's statuses.
var selfStatusWords = map[check.Status]string{check.Info: "info", check.OK: "ok", check.Warn: "warning", check.Fail: "error"}

// unattendedSelf is vmchamp unattended self status: self status as
// JSON, every item, the fine ones too. It exits 1 if something fails,
// as self status.
func unattendedSelf(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "status" {
		if len(args) > 0 && isHelp(args[0]) {
			parseFlags(newFlags("unattended self status"), args)
		}
		commandError("unattended self", "which command? status")
	}
	fl := newFlags("unattended self status")
	parseFlags(fl, args[1:])
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	sections, _, err := selfSections(ctx, true)
	if err != nil {
		return err
	}
	r := selfReport{Sections: []selfSection{}}
	for _, sec := range sections {
		js := selfSection{Title: sec.Title, Items: []selfItem{}}
		for _, it := range sec.Items {
			switch it.Status {
			case check.Fail:
				r.Errors++
			case check.Warn:
				r.Warnings++
			}
			js.Items = append(js.Items, selfItem{Status: selfStatusWords[it.Status], Label: ui.Clean(it.Label),
				Detail: ui.Clean(it.Detail), Hint: ui.Clean(it.Hint), Brief: ui.Clean(it.Brief)})
		}
		r.Sections = append(r.Sections, js)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	if r.Errors > 0 {
		os.Exit(1)
	}
	return nil
}
