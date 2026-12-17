package main

// vmchamp mounts: the extra host dirs of machines (package mounts), the
// project's (settings mounts) and every machine's (vmchamp's config,
// --global). add checks a dir as start will (there now, beside the
// others); a sensitive or rw one asks first, after a warning. A vm takes
// a change at its next start, a container is replaced then.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// globalMounts are the entries of vmchamp's config (mounts), as
// loadConfig read them.
var globalMounts []mounts.Entry

var mountsCommands = []string{"add", "rm", "open", "close"}

var mountsSubDescs = map[string]string{
	"add":   "mount host dirs in the machine, read-only unless --rw",
	"rm":    "take dirs off the mounts",
	"open":  "mount a dir of the machine on the host (sshfs, NFS on a Mac)",
	"close": "unmount a dir that open mounted",
}

type mountsOpts struct {
	global, rw, yes *bool
	machine         *string
}

func mountsFlags() (*flag.FlagSet, mountsOpts) {
	fl := newFlags("mounts")
	var o mountsOpts
	o.global = fl.Bool("global", false, "the mounts of every machine (the vmchamp config), not those of the project")
	o.rw = fl.Bool("rw", false, "add: the machine may write in it (asks first)")
	o.yes = fl.Bool("yes", false, "add: do not ask (--rw, a sensitive dir)")
	fl.BoolVar(o.yes, "y", false, "") // -y: hidden, help shows it by --yes
	o.machine = machineFlag(fl)
	return fl, o
}

// mountsCmd is vmchamp mounts [-m NAME|DIR | --global],
// mounts add|rm [-m NAME|DIR | --global] [--rw] DIR...,
// mounts open [-m NAME|DIR] MACHINE_PATH HOST_DIR or mounts close HOST_DIR.
func mountsCmd(ctx context.Context, args []string) error {
	fl, o := mountsFlags()
	pos := parseInterspersed(fl, args)
	sub := ""
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
		if !slices.Contains(mountsCommands, sub) {
			commandError(fl.Name(), "unknown %q: add, rm, open or close, or none to list them", sub)
		}
	}
	switch sub {
	case "open":
		return mountsOpen(ctx, o, pos)
	case "close":
		if *o.machine != "" || *o.global || *o.rw || *o.yes {
			commandError("mounts close", "close takes only the host dir: it names the mount")
		}
		if len(pos) != 1 {
			commandError("mounts close", "which host dir? As in: vmchamp mounts close ~/mnt/build")
		}
		return closeSSHFSDir(os.Stdout, pos[0])
	}
	switch {
	case *o.global && *o.machine != "":
		commandError(fl.Name(), "-m or --global, not both")
	case sub != "add" && (*o.rw || *o.yes):
		commandError(fl.Name(), "--rw and --yes are only for add")
	case sub == "" && len(pos) > 0:
		commandError(fl.Name(), "unexpected arguments %q: vmchamp mounts add DIR adds one", pos)
	case sub != "" && len(pos) == 0:
		commandError(fl.Name(), "which dir? As in: vmchamp mounts %s ~/dotfiles", sub)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var es []mounts.Entry
	for _, a := range pos {
		e, err := mounts.Parse(entryPath(a, home))
		if err != nil {
			return err
		}
		e.RW = e.RW || *o.rw
		es = append(es, e)
	}
	if *o.global {
		if sub == "" {
			return listMounts(os.Stdout, nil, nil)
		}
		return changeGlobalMounts(ctx, os.Stdout, sub == "add", es, *o.yes)
	}
	p, err := target(ctx, *o.machine)
	if err != nil {
		return err
	}
	engine.SetLockOwner("mounts " + p.Name)
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(path)
	if err != nil {
		return err
	}
	if sub == "" {
		fmt.Fprintln(os.Stdout, ui.Bold("into the machine"))
		if err := listMounts(&indented{w: os.Stdout}, p, s); err != nil {
			return err
		}
		ui.Section(os.Stdout, "from the machine")
		listSSHFS(os.Stdout, sshfsOf(p))
		return nil
	}
	if s == nil && sub == "rm" {
		fmt.Fprintf(os.Stdout, "%s  nothing removed%s\n", ui.Bold(p.Name), ui.Aside("no mounts yet"))
		return nil
	}
	if s == nil {
		return fmt.Errorf("%s has no settings yet: %s first", p.Name, ui.Cyan(setupCommand(p)))
	}
	env, err := mounts.EnvOf(p)
	if err != nil {
		return err
	}
	have := s.MountEntries()
	reals := map[string]string{}
	changed, err := changeMounts(ctx, os.Stdout, p.Name, &have, globalMounts, sub == "add", es, env, *o.yes, reals, machineWrites(ctx))
	if err != nil || !changed {
		return err
	}
	s.Mounts = mounts.FormatList(have)
	if err := saveSettings(p, s); err != nil {
		return err
	}
	if rpath, err := p.MountsFile(); err != nil {
		return err
	} else if err := saveReals(rpath, reals); err != nil {
		return err
	}
	m, _ := ownVM(ctx, p, io.Discard)
	fmt.Fprintf(os.Stdout, "%s %s %s\n", mountsApply(m, s.Backend), ui.Dim("·"), ui.Cyan(appliesBy(m, []string{"mounts"}, resize{}, hereOpt(p))))
	return nil
}

// mountsOpen is mounts open [-m NAME|DIR] MACHINE_PATH HOST_DIR.
func mountsOpen(ctx context.Context, o mountsOpts, pos []string) error {
	if *o.global || *o.rw || *o.yes {
		commandError("mounts open", "open takes only -m")
	}
	if len(pos) != 2 {
		commandError("mounts open", "open needs a machine path and a host dir, as in: vmchamp mounts open /home/champ/build ~/mnt/build")
	}
	p, err := target(ctx, *o.machine)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err != nil {
		return err
	}
	return openSSHFS(os.Stdout, sshfsOpenReq{p: p, m: m, conf: sshConfigPath(home, p.Name), machine: pos[0], host: pos[1]})
}

// indented writes each line to w indented 2.
type indented struct {
	w   io.Writer
	mid bool // within a line
}

func (in *indented) Write(b []byte) (int, error) {
	for _, line := range strings.SplitAfter(string(b), "\n") {
		if line == "" {
			continue
		}
		if !in.mid {
			if _, err := io.WriteString(in.w, "  "); err != nil {
				return 0, err
			}
		}
		if _, err := io.WriteString(in.w, line); err != nil {
			return 0, err
		}
		in.mid = !strings.HasSuffix(line, "\n")
	}
	return len(b), nil
}

// entryPath is the argument a as an entry's path: a dir under home as
// ~/… (the shell expanded the ~), a relative one made absolute.
func entryPath(a, home string) string {
	path, suffix := a, ""
	for _, s := range []string{":rw", ":ro"} {
		if p, ok := strings.CutSuffix(a, s); ok {
			path, suffix = p, s
		}
	}
	if path != "" && !filepath.IsAbs(path) && !strings.HasPrefix(path, "~") {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	if filepath.IsAbs(path) {
		path = filepath.Clean(path)
		switch rel, err := filepath.Rel(home, path); {
		case err != nil || rel == ".." || strings.HasPrefix(rel, "../"):
		case rel == ".":
			path = "~"
		default:
			path = "~/" + rel
		}
	}
	return path + suffix
}

// mountsApply says when a change of the mounts applies to the machine m
// of backend.
func mountsApply(m *engine.Machine, backend string) string {
	if engine.Resizable(backend, "mounts") {
		return "the next start applies it"
	}
	if m == nil {
		return "the first start applies it"
	}
	return "the next start replaces the machine for it, keeping its home and /work"
}

// changeMounts adds es to have (add) or removes their paths, reporting
// on w as name's: an added dir must be one start takes (mounts.Resolve
// in env, and mounts.ResolveAll beside global and have); one there
// already is only reported (its rw changed to es's); a sensitive or rw
// one, or one a machine writes on the way of (writes), asks first (its
// warnings), unless yes. reals gets each changed entry's real path, ""
// for a removed one (saveReals).
func changeMounts(ctx context.Context, w io.Writer, name string, have *[]mounts.Entry, global []mounts.Entry, add bool, es []mounts.Entry, env mounts.Env, yes bool, reals map[string]string, writes func(string) string) (bool, error) {
	changed := false
	for _, e := range es {
		i := mounts.Index(*have, e.Path)
		if !add {
			if i < 0 {
				fmt.Fprintf(w, "%s  nothing removed%s\n", ui.Bold(name), ui.Aside("no mount "+e.Path))
				continue
			}
			*have = slices.Delete(*have, i, i+1)
			reals[e.Path] = ""
			fmt.Fprintf(w, "%s  removed %s\n", ui.Bold(name), e.Path)
			changed = true
			continue
		}
		if i >= 0 && (*have)[i] == e {
			fmt.Fprintf(w, "%s has %s already\n", name, e)
			continue
		}
		m, err := mounts.Resolve(e, env)
		if err != nil {
			return false, fmt.Errorf("%s: %w", e.Path, err)
		}
		next := slices.Clone(*have)
		if i >= 0 {
			next[i] = e
		} else {
			next = append(next, e)
		}
		if _, err := mounts.ResolveAll(mounts.Merge(global, next), env); err != nil {
			var me *mounts.Error
			if errors.As(err, &me) && me.Mount.Path != e.Path {
				return false, fmt.Errorf("%s: then %s is %v", e.Path, me.Mount.Path, me.Err)
			}
			return false, fmt.Errorf("%s: %w", e.Path, errors.Unwrap(err))
		}
		written := ""
		if writes != nil {
			written = writes(e.Expand(env.Home))
		}
		if m.Warning != "" || e.RW || written != "" {
			ok, err := confirmMount(ctx, w, m, written, yes)
			if err != nil || !ok {
				return changed, err
			}
		}
		*have = next
		reals[e.Path] = m.Host
		fmt.Fprintf(w, "%s  added %s %s %s\n", ui.Bold(name), e.Path, ui.Dim("·"), rwWord(e.RW))
		changed = true
	}
	return changed, nil
}

func rwWord(rw bool) string {
	if rw {
		return ui.Yellow("rw")
	}
	return "read-only"
}

// rwWarning is what a rw mount of e means, before add asks.
func rwWarning(e mounts.Entry) string {
	return fmt.Sprintf("%s rw: the machine may change every file in it, and the host sees it at once.\n"+
		"  · files the host runs later may then come from the machine: a .bashrc, an agent's skills and\n"+
		"    hooks, a repo's .git/hooks and .git/config, which git on the host runs\n"+
		"  · machines writing the same dir get in each other's way", e.Path)
}

// sensitiveWarning is what mounting m, a sensitive dir, means.
func sensitiveWarning(m mounts.Mount) string {
	can := "read them"
	if m.RW {
		can = "read and change them"
	}
	return fmt.Sprintf("%s: %s.\n  The machine, and any agent in it, can %s.", m.Path, m.Warning, can)
}

// confirmMount warns of m (sensitive, rw, written: where a machine
// writes on its way) and asks; yes answers it. Without a terminal and
// without yes, an error naming --yes.
func confirmMount(ctx context.Context, w io.Writer, m mounts.Mount, written string, yes bool) (bool, error) {
	if m.Warning != "" {
		ui.Warn(w, "%s", sensitiveWarning(m))
	}
	if written != "" {
		ui.Warn(w, "%s: %s.\n  That machine can change its files, or swap it for a symlink, which start then refuses.", m.Path, written)
	}
	if m.RW {
		ui.Warn(w, "%s", rwWarning(m.Entry))
	}
	if yes {
		return true, nil
	}
	q := "mount " + m.Path + " anyway?"
	if m.RW {
		q = "mount " + m.Path + " rw?"
	}
	if !canAsk() {
		return false, wouldAsk(q, "--yes")
	}
	return ui.Confirm(ctx, stdin, w, q, false)
}

// changeGlobalMounts changes the mounts of vmchamp's config.
func changeGlobalMounts(ctx context.Context, w io.Writer, add bool, es []mounts.Entry, yes bool) error {
	path, err := project.ConfigFile()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	env := mounts.Env{Home: home}
	if e, err := mounts.EnvOf(project.Scratch("x")); err == nil {
		env = e
	}
	have := slices.Clone(globalMounts)
	reals := map[string]string{}
	changed, err := changeMounts(ctx, w, "every machine", &have, nil, add, es, env, yes, reals, machineWrites(ctx))
	if err != nil || !changed {
		return err
	}
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	nb := config.Set(b, "mounts", mounts.FormatList(have))
	if _, err := config.Parse(nb); err != nil {
		return brokenConfig(path, err)
	}
	if err := config.WriteFile(path, nb); err != nil {
		return err
	}
	if rpath, err := project.GlobalMountsFile(); err != nil {
		return err
	} else if err := saveReals(rpath, reals); err != nil {
		return err
	}
	k, _ := config.Lookup("mounts")
	fmt.Fprintln(w, k.Consequence)
	return nil
}

// listMounts lists the mounts of p's machine (s its settings, nil if
// none yet): every machine's, then the project's; p nil: every
// machine's alone.
func listMounts(w io.Writer, p *project.Project, s *settings.Settings) error {
	var own []mounts.Entry
	if s != nil {
		own = s.MountEntries()
	}
	ms := mounts.Merge(globalMounts, own)
	if len(ms) == 0 {
		opt := " --global"
		if p != nil {
			opt = hereOpt(p)
		}
		fmt.Fprintf(w, "no mounts %s %s\n", ui.Dim("·"), ui.Cyan("vmchamp mounts add"+opt+" DIR"))
		return nil
	}
	var env mounts.Env
	var err error
	if p != nil {
		env, err = mounts.EnvOf(p)
	} else {
		env, err = mounts.EnvOf(project.Scratch("x"))
	}
	if err != nil {
		return err
	}
	width, gwidth := 0, 0
	for _, m := range ms {
		width = max(width, len(m.Path))
		if r, err := mounts.Resolve(m.Entry, env); err == nil {
			gwidth = max(gwidth, len(r.Guest))
		}
	}
	for _, m := range ms {
		where := ""
		if m.Global {
			where = ui.Aside("every machine")
		}
		r, err := mounts.Resolve(m.Entry, env)
		switch {
		case errors.Is(err, mounts.ErrMissing):
			fmt.Fprintf(w, "%-*s  %s%s\n", width, m.Path, ui.Red("missing: start fails"), where)
		case err != nil:
			fmt.Fprintf(w, "%-*s  %s%s\n", width, m.Path, ui.Red(err.Error()), where)
		default:
			if r.Warning != "" {
				where += " " + ui.Dim("·") + " " + ui.Yellow(r.Warning)
			}
			fmt.Fprintf(w, "%-*s  → %-*s  %s%s\n", width, m.Path, gwidth, r.Guest, rwWord(m.RW), where)
		}
	}
	return nil
}

// resolveMounts resolves the mounts of p's machine (vmchamp's config's
// and s's) on this host and records their key in s (MountsKey), or
// says which one start cannot take and what to do.
func resolveMounts(p *project.Project, s *settings.Settings) ([]mounts.Mount, error) {
	env, err := mounts.EnvOf(p)
	if err != nil {
		return nil, err
	}
	ms, err := mounts.ResolveAll(mounts.Merge(globalMounts, s.MountEntries()), env)
	if err != nil {
		var me *mounts.Error
		if errors.As(err, &me) {
			rm := "vmchamp mounts rm " + me.Mount.Path + hereOpt(p)
			if me.Mount.Global {
				rm = "vmchamp mounts rm --global " + me.Mount.Path
			}
			if errors.Is(err, mounts.ErrMissing) {
				return nil, fmt.Errorf("%v · create it, or take it off: %s", err, ui.Cyan(rm))
			}
			return nil, fmt.Errorf("%v: %s", err, ui.Cyan(rm))
		}
		return nil, err
	}
	if err := pinMounts(p, ms); err != nil {
		return nil, err
	}
	s.MountsKey, s.MountsResolved = mounts.Key(ms), true
	return ms, nil
}

// pinMounts refuses a mount of ms whose real path is not the one
// recorded when it was added (mounts.Pin; a symlink on its way changed)
// and records the real path of one without a record.
func pinMounts(p *project.Project, ms []mounts.Mount) error {
	for _, global := range []bool{true, false} {
		path, err := project.GlobalMountsFile()
		if !global {
			path, err = p.MountsFile()
		}
		if err != nil {
			return err
		}
		rec, err := mounts.LoadReals(path)
		if err != nil {
			return err
		}
		added, err := mounts.Pin(ms, rec, global)
		var mv *mounts.Moved
		if errors.As(err, &mv) {
			opt := hereOpt(p)
			if global {
				opt = " --global"
			}
			return fmt.Errorf("%v; if you moved it yourself: %s, then %s", err,
				ui.Cyan("vmchamp mounts rm"+opt+" "+mv.Mount.Path), ui.Cyan("vmchamp mounts add"+opt+" "+mv.Mount.String()))
		}
		if added {
			if err := mounts.SaveReals(path, rec); err != nil {
				return err
			}
		}
	}
	return nil
}

// machineWrites is, for mounts add, what says whether a machine writes on
// the way of the dir abs ("" if none): the machines' homes on the host,
// their project dirs and rw mounts (as engines list them now; one that
// does not answer is left out).
func machineWrites(ctx context.Context) func(abs string) string {
	var trees []mountTree
	if homes, err := project.HomesDir(); err == nil {
		trees = append(trees, mountTree{homes, "the machines' homes"})
	}
	if home, err := project.Login().HomeDir(); err == nil {
		trees = append(trees, mountTree{home, "the home of the login machine"})
	}
	ms, _, _ := installedMachines(ctx)
	for _, m := range ms {
		name := project.NameOf(m.Name)
		if d := m.Labels[engine.ProjectLabel]; d != "" && !project.NotOurs(d) {
			trees = append(trees, mountTree{d, "the project directory of the machine " + name})
		}
		for _, v := range strings.Split(m.Labels[engine.SettingLabel("mounts")], ",") {
			if f := strings.Split(v, ":"); len(f) == 2 && f[0] != "" {
				trees = append(trees, mountTree{f[0], "a rw mount of the machine " + name})
			}
		}
	}
	return func(abs string) string { return writtenBy(abs, trees) }
}

// mountTree is a dir a machine writes, and what it is.
type mountTree struct{ dir, what string }

// writtenBy is the warning for abs when it is reached through an entry in
// one of trees (dir, what it is), "" if none. A tree that is not there is
// skipped.
func writtenBy(abs string, trees []mountTree) string {
	for _, t := range trees {
		entry, _, err := project.LookedUpIn(abs, []string{t.dir})
		if err != nil || entry == "" {
			continue
		}
		return fmt.Sprintf("it is reached through %s, in %s, where a machine writes", tildePath(entry), t.what)
	}
	return ""
}

// saveReals records in the file path (a MountsFile) the real paths
// changeMounts gave (set: added, "": removed).
func saveReals(path string, changes map[string]string) error {
	rec, err := mounts.LoadReals(path)
	if err != nil {
		return err
	}
	for k, v := range changes {
		if v == "" {
			delete(rec, k)
		} else {
			rec[k] = v
		}
	}
	return mounts.SaveReals(path, rec)
}

// mountsComplete completes the words after vmchamp mounts: subcommands,
// options, then add's dirs (the shell's) and rm's entries (the project's,
// or with --global every machine's).
func mountsComplete(ctx context.Context, w io.Writer, words []string) {
	words, machine, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	var pos []string
	global := false
	for _, a := range prev {
		switch {
		case a == "--global":
			global = true
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	sub := ""
	if len(pos) > 0 && slices.Contains(mountsCommands, pos[0]) {
		sub = pos[0]
	}
	if strings.HasPrefix(cur, "-") {
		if sub != "open" && sub != "close" {
			cs = append(cs, cand{"--global", "the mounts of every machine, not those of the project"})
		}
		if sub == "add" {
			cs = append(cs, cand{"--rw", "the machine may write in it (asks first)"}, cand{"--yes", "do not ask (--rw, a sensitive dir)"})
		}
		if !global && sub != "close" {
			cs = append(cs, machineOptCand)
		}
		cs = append(cs, cand{"--help", "show help"})
		return
	}
	switch sub {
	case "":
		if len(pos) == 0 {
			for _, s := range mountsCommands {
				cs = append(cs, cand{s, mountsSubDescs[s]})
			}
		}
	case "add":
		cs = pathCands(compDirs)
	case "open":
		switch len(pos) {
		case 1:
			cs = machinePathCands(ctx, machine, cur)
		case 2:
			cs = pathCands(compDirs)
		}
	case "close":
		if len(pos) == 1 {
			for _, o := range allSSHFS() {
				cs = append(cs, cand{tildePath(o.Host), "← " + o.Machine})
			}
		}
	case "rm":
		have, _ := mounts.ParseList(currentConfig("mounts"))
		if !global {
			p := completeProject(ctx, machine)
			if p == nil {
				return
			}
			path, err := p.SettingsFile()
			if err != nil {
				return
			}
			s, err := settings.Load(path)
			if err != nil || s == nil {
				return
			}
			have = s.MountEntries()
		}
		home := homeDir()
		var given []string
		for _, a := range pos[1:] {
			given = append(given, entryPath(a, home))
		}
		for _, e := range have {
			if !slices.Contains(given, e.Path) && !slices.Contains(given, e.String()) {
				cs = append(cs, cand{e.Path, rwWordPlain(e.RW)})
			}
		}
	}
}

// machinePathCands complete open's MACHINE_PATH cur in machine (""
// the current dir's): always absolute, as a ~ would read as the host's
// home. The machine user's home and /work, and when the machine runs the
// dirs in it that complete cur (machineSubdirs; a machine is never
// started). Names a shell would have to quote are left out.
func machinePathCands(ctx context.Context, machine, cur string) []cand {
	p := completeProject(ctx, machine)
	if p == nil {
		return nil
	}
	m, _ := ownVM(ctx, p, io.Discard)
	return machinePathCandsOf(ctx, p, m, cur)
}

// machinePathCandsOf is machinePathCands for p's machine m (nil: none).
func machinePathCandsOf(ctx context.Context, p *project.Project, m *engine.Machine, cur string) []cand {
	home := "/home/" + userOf(p, m) + "/"
	cs := []cand{{home, "the machine user's home"}, {"/work/", "the project dir"}}
	i := strings.LastIndexByte(cur, '/')
	if m == nil || m.State != "running" || !strings.HasPrefix(cur, "/") {
		return cs
	}
	dir, base := cur[:i+1], cur[i+1:]
	for _, n := range machineSubdirs(ctx, sshConfigPath(homeDir(), p.Name), thisSetup().OpenAlias(p.Name), dir) {
		w := dir + n + "/"
		if n == "" || !strings.HasPrefix(n, base) || strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".") ||
			strings.IndexFunc(n, func(r rune) bool { return !compPlain(r) }) >= 0 ||
			slices.ContainsFunc(cs, func(c cand) bool { return c.word == w }) {
			continue
		}
		cs = append(cs, cand{w, ""})
	}
	return cs
}

func rwWordPlain(rw bool) string {
	if rw {
		return "rw"
	}
	return "read-only"
}

// mountsLine is status's line of the mounts of a machine with the
// settings s (every machine's too): "" for none.
func mountsLine(s *settings.Settings) string {
	var ws []string
	for _, m := range mounts.Merge(globalMounts, s.MountEntries()) {
		w := m.Path
		if m.RW {
			w += " " + ui.Yellow("rw")
		}
		ws = append(ws, w)
	}
	return strings.Join(ws, " · ")
}

// mountDirCands are the dirs that complete item, a path being typed as
// a mounts entry (~/… or /…): each with a trailing /, so the shell goes
// on into it. Hidden ones only once a dot is typed.
func mountDirCands(item, home string) []string {
	if item == "" {
		return []string{"~/", "/"}
	}
	if item == "~" {
		return []string{"~/"}
	}
	abs := item
	if strings.HasPrefix(item, "~/") {
		abs = home + item[1:]
	}
	if !filepath.IsAbs(abs) {
		return nil
	}
	dir, base := abs[:strings.LastIndexByte(abs, '/')+1], abs[strings.LastIndexByte(abs, '/')+1:]
	shown := item[:len(item)-len(base)]
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var cs []string
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, base) || strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".") || strings.IndexFunc(n, badPathRune) >= 0 {
			continue
		}
		if fi, err := os.Stat(dir + n); err != nil || !fi.IsDir() {
			continue
		}
		cs = append(cs, shown+n+"/")
	}
	return cs
}

// badPathRune is a character no mounts entry may have (mounts.Parse).
func badPathRune(r rune) bool {
	_, err := mounts.Parse("/" + string(r))
	return err != nil
}

// currentConfig is key's value in vmchamp's config file, "" if it sets
// none (or cannot be read): offered first by self config's completion.
func currentConfig(key string) string {
	path, err := project.ConfigFile()
	if err != nil {
		return ""
	}
	b, err := config.ReadFile(path)
	if err != nil || config.Origin(b, key) == 0 {
		return ""
	}
	c, err := config.Parse(b)
	k, kerr := config.Lookup(key)
	if err != nil || kerr != nil {
		return ""
	}
	return k.Get(c)
}
