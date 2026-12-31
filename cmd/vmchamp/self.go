package main

// vmchamp self: vmchamp itself and what it keeps on this host, apart from
// the projects (status, upgrade, config, rebuild, repair, uninstall).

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

var selfCmds = []subcommand{
	{"status", "check the host and list problems with fixes", selfStatus,
		func() *flag.FlagSet { fl, _ := selfStatusFlags(); return fl }},
	{"upgrade", "install the newest signed release", selfUpgrade,
		func() *flag.FlagSet { fl, _ := selfUpgradeFlags(); return fl }},
	{"config", "show or change the vmchamp settings", runConfig,
		func() *flag.FlagSet { fl, _ := configFlags(); return fl }},
	{"rebuild", "rebuild the base images with fresh packages", selfRebuild,
		selfRebuildFlags},
	{"repair", "set up the parts of vmchamp again", selfRepair,
		func() *flag.FlagSet { fl, _ := selfRepairFlags(); return fl }},
	{"uninstall", "remove everything vmchamp keeps on this host", selfUninstall,
		func() *flag.FlagSet { fl, _, _, _ := selfUninstallFlags(); return fl }},
}

// selfComplete completes vmchamp self: commands, their options and
// values; for config its keys, edit and a key's values.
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
	sc := findSubcommand(selfCmds, prev[0])
	if sc == nil {
		return
	}
	fl := sc.flags()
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
	if slices.ContainsFunc(pos, func(a string) bool { return !strings.Contains(a, "=") }) {
		return // edit, or a KEY to show: nothing follows
	}
	cs = kvCands(cur, pos, configKV())
	if len(pos) == 0 && !strings.Contains(cur, "=") {
		cs = append(cs, cand{"edit", "open the file in the editor"})
	}
}

func self(ctx context.Context, args []string) error {
	args = helpFirst("self", args)
	if len(args) == 0 || isHelp(args[0]) {
		commandHelp(os.Stdout, "self", nil)
		return nil
	}
	return runSubcommand(ctx, "self", selfCmds, args)
}

// init lists selfCmds on self's help page.
func init() {
	p := pages["self"]
	p.cmds, p.descs = nil, nil
	for _, c := range selfCmds {
		p.cmds = append(p.cmds, c.name)
		p.descs = append(p.descs, c.summary)
	}
	pages["self"] = p
}

func selfStatusFlags() (fl *flag.FlagSet, verbose *bool) {
	fl = newFlags("self status")
	verbose = fl.Bool("verbose", false, "also show what is fine")
	return fl, verbose
}

// selfStatus runs all checks in parallel with timeouts and prints the
// problems with fixes (--verbose: everything). Read-only, works outside
// a project; exits 1 on a failure vmchamp cannot work with.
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

// selfSections runs check.Sections on all machines and on the current
// directory's project, if it has settings.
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
	le := leftoverEnv(mctx, home, e.Project)
	cancel()
	e.Machines, e.MachinesErr, e.Silent = le.Machines, le.MachinesErr, le.Silent
	return runSections(e, check.Sections, sectionTimeout), e.Machines, nil
}

// hereProject is the current directory's project and settings, nil if none saved.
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
	// As status: its machine's engine, whatever DOCKER_HOST says.
	useSavedEngine(p)
	return p, s
}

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

var selfStatusWords = map[check.Status]string{check.Info: "info", check.OK: "ok", check.Warn: "warning", check.Fail: "error"}

// unattendedSelf is self status as JSON with every item; exits 1 like self status.
func unattendedSelf(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "status" {
		if len(args) > 0 && isHelp(args[0]) {
			parseFlags(newFlags("unattended self status"), args)
		}
		commandError("unattended self", "name a command: status")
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
