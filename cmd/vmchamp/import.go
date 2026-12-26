package main

// vmchamp import sets up the project of an export file (vmchamp export)
// on this host, with the receiving end of vmchamp fork. The file is
// untrusted: whoever made it chose its settings, rules, custom setup and
// features, so import leaves out what would hand the machine this host's
// logins, shows the rest and asks.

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
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

func importFlags() (fl *flag.FlagSet, yes *bool) {
	fl = newFlags("import")
	yes = fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "")
	return fl, yes
}

// errNotImported ends the receive when the user says no.
var errNotImported = errors.New("nothing imported")

// importCmd is "vmchamp import [--yes] FILE [DIR]".
func importCmd(ctx context.Context, args []string) error {
	fl, yes := importFlags()
	rest := parseInterspersed(fl, args)
	if len(rest) < 1 || len(rest) > 2 {
		commandError("import", "name the file, and the new project directory if you want another: vmchamp import FILE [DIR]")
	}
	path, dir := rest[0], ""
	if len(rest) == 2 {
		dir = rest[1]
	}
	e, err := fork.OpenFile(path)
	if err != nil {
		return err
	}
	defer e.Close()
	start := time.Now()
	task := ui.NewTask("import", start)
	defer task.Stop()
	task.Phase("checking the file")
	of := " of " + ui.Bytes(e.Size())
	if err := e.Verify(ctx, func(n int64) { task.Detail(ui.Bytes(n) + of) }); err != nil {
		return fmt.Errorf("%s %w", path, err)
	}
	im := &importSrc{file: path, dir: dir, machines: forkMachines(ctx)}
	im.confirm = func() error {
		defer task.Ask()()
		im.show(os.Stdout)
		if *yes {
			task.Phase("unpacking")
			return nil
		}
		if !canAsk() {
			words := []string{"vmchamp", "import", "--yes"}
			for _, r := range rest {
				words = append(words, shellWord(r))
			}
			return fmt.Errorf("no terminal to ask: %s", ui.Cyan(strings.Join(words, " ")))
		}
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, "import it?", false)
		if err == nil && !ok {
			err = errNotImported
		}
		if err == nil {
			task.Phase("unpacking")
		}
		return err
	}
	err = e.Receive(version.String(), im.place, func(n int64) { task.Detail(ui.Bytes(n) + of) })
	took := task.Elapsed()
	task.Stop()
	if errors.Is(err, errNotImported) {
		fmt.Println(errNotImported)
		return nil
	}
	if im.own != nil {
		return im.own
	}
	if err != nil {
		return importError(err)
	}
	im.done(ctx, os.Stdout, took)
	return nil
}

// importComplete completes the last of words after vmchamp import: the
// file, then the directory, or an option.
func importComplete(_ context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	args := 0
	for _, a := range prev {
		if !strings.HasPrefix(a, "-") {
			args++
		}
	}
	switch {
	case strings.HasPrefix(cur, "-"):
		fl, _ := importFlags()
		writeCands(w, flagCands(fl, prev), cur)
	case args == 0:
		writeCands(w, pathCands(compKeyFiles), cur)
	case args == 1:
		writeCands(w, pathCands(compDirs), cur)
	}
}

// importError is a receive's err for the terminal: the file's text in it
// brings no escapes, and no command to run but the receive's own (Fix).
func importError(err error) error {
	var re *fork.RemoteError
	if errors.As(err, &re) {
		if re.Fix != "" {
			return fmt.Errorf("%s: %s", ui.Clean(re.Msg), ui.Clean(re.Fix))
		}
		return ui.Untrusted(errors.New(ui.Clean(re.Msg)))
	}
	return ui.Untrusted(errors.New(ui.Clean(err.Error())))
}

// importSrc is what an import puts in place, for its question and result.
type importSrc struct {
	file, dir string // as the user gave them, dir "" if not
	machines  func() ([]engine.Machine, error)
	confirm   func() error

	m    *fork.Manifest
	pl   *fork.Place
	plan *fork.Plan
	s    *settings.Settings // as in the file, but for mounts and devices
	own  error              // of import itself, without the file's text
}

// fail ends the receive with an error of import's own.
func (im *importSrc) fail(err error) error {
	im.own = err
	return err
}

// place is where the project of the file goes here (fork.Receive's place).
func (im *importSrc) place(m *fork.Manifest) (*fork.Place, error) {
	im.m = m
	if !project.ValidName(m.Name) || project.Reserved(m.Name) {
		return nil, fmt.Errorf("%q is not a machine name", m.Name)
	}
	switch {
	case m.Scratch && im.dir != "":
		return nil, im.fail(fmt.Errorf("%s is a scratch machine, without a directory: leave %s out", m.Name, im.dir))
	case m.Scratch:
	case im.dir == "" && m.NoDir:
		return nil, im.fail(errors.New("the file is without the project directory: name where it is here: " + ui.Cyan("vmchamp import "+shellWord(im.file)+" DIR")))
	default:
		dir, err := filepath.Abs(cmpOr(im.dir, m.Name))
		if err != nil {
			return nil, err
		}
		m.Dir = dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	ms, merr := im.machines()
	pl, err := placeOf(m, "this host", "here", home, func() ([]engine.Machine, error) { return ms, merr }, func(s *settings.Settings) {
		was := *s
		im.s = &was
		// This host's logins and keys, which the machine would get
		// without being asked for: whoever made the file chose them.
		s.Auth, s.SSHKeys = nil, nil
	})
	if err != nil {
		return nil, err
	}
	if !m.Scratch {
		p := project.At(pl.Dir)
		p.Name = m.Name
		// As start does: no directory where a machine could reach the host.
		others := placeOthers(p, ms)
		if err := project.CheckPlace(p, append(others, savedProjects(p, others)...)); err != nil {
			return nil, im.fail(err)
		}
	}
	pl.Import = true
	pl.Confirm = func(plan *fork.Plan) error {
		im.plan = plan
		if err := im.confirm(); err != nil {
			return im.fail(err)
		}
		return nil
	}
	im.pl = pl
	return pl, nil
}

// maxRulesShown bounds the rules the question lists.
const maxRulesShown = 20

// show prints what comes in, for the question. Names and texts are the
// file's: cleaned.
func (im *importSrc) show(w io.Writer) {
	m, s := im.m, im.s
	from := ui.Clean(m.From)
	if t, err := time.Parse(time.RFC3339, m.Made); err == nil {
		from += " " + t.Local().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(w, "%s from %s%s\n", ui.Bold(m.Name), tildePath(im.file), ui.Aside(strings.TrimSpace("made on "+from+" by vmchamp "+ui.Cut(ui.Clean(m.Version), 40))))
	var kv ui.KVList
	size := func(pt *fork.Part) string {
		return fmt.Sprintf("%s (%d %s)", ui.Bytes(pt.Bytes), pt.Files, plural(pt.Files, "file"))
	}
	if pt := m.Part(fork.PartDir); pt != nil {
		kv.Add("project", "%s", tildePath(im.pl.Dir)+ui.Aside(size(pt)))
	} else if !m.Scratch {
		kv.Add("project", "%s", tildePath(im.pl.Dir)+ui.Aside("there already, not in the file"))
	}
	if pt := m.Part(fork.PartHome); pt != nil {
		kv.Add("home", "%s", size(pt))
	}
	kv.Add("settings", "%s", s.Backend+ui.Aside(s.Linux().Name)+ui.Aside("network "+s.Network))
	if s.GPU != "" {
		kv.Add("gpu", "%s", s.GPU+ui.Aside("the machine uses the GPU of this host"))
	}
	if len(s.Auth) > 0 {
		kv.Add("logins", "%s", strings.Join(s.Auth, ", ")+ui.Aside("left out: give the machine yours again"))
	}
	if m.Custom != nil {
		n := len(strings.Split(strings.TrimRight(*m.Custom, "\n"), "\n"))
		kv.Add("custom setup", "%s", fmt.Sprintf("%d %s", n, plural(n, "line"))+ui.Aside("runs as root in the machine"))
	}
	var groups []string
	for _, g := range im.plan.Groups.Add {
		groups = append(groups, g.Name)
	}
	if len(groups) > 0 {
		kv.Add("groups", "%s", strings.Join(groups, ", ")+ui.Aside("global, added here"))
	}
	var features []string
	for n := range im.plan.Features.Add {
		features = append(features, n)
	}
	slices.Sort(features)
	if len(features) > 0 {
		kv.Add("features", "%s", strings.Join(features, ", ")+ui.Aside("added to yours, installed as root in the machine"))
	}
	kv.Write(w)
	im.showRules(w)
	for _, n := range im.pl.Notes {
		ui.Warn(w, "%s", ui.Clean(n))
	}
	if s.Network == engine.NetAll {
		ui.Warn(w, "network all: the machine reaches this host and its networks")
	}
	for _, g := range im.hides(groups) {
		ui.Warn(w, "the group %s takes the place of the one of vmchamp, for every project here", g)
	}
}

// showRules lists the network rules as written, without comments: they
// may open this host or its networks.
func (im *importSrc) showRules(w io.Writer) {
	if im.m.Rules == nil {
		return
	}
	var rules []string
	for l := range strings.Lines(*im.m.Rules) {
		l, _, _ = strings.Cut(l, "#")
		if l = ui.Clean(l); l != "" {
			rules = append(rules, l)
		}
	}
	if len(rules) == 0 {
		return
	}
	ui.Section(w, "network rules")
	for i, l := range rules {
		if i == maxRulesShown {
			fmt.Fprintf(w, "    %s\n", ui.Dim(fmt.Sprintf("%d more", len(rules)-i)))
			break
		}
		fmt.Fprintf(w, "    %s\n", l)
	}
	fmt.Fprintln(w)
}

// hides are those of the global groups names that take the place of a
// group vmchamp or a built-in feature has.
func (im *importSrc) hides(names []string) []string {
	own := egress.ShippedGroups(distroGroups(), distroGroup(im.s.Linux()))
	if b, err := guest.Builtin(); err == nil {
		own = append(own, guest.FilterGroups(b)...)
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return !slices.ContainsFunc(own, func(g egress.Group) bool { return g.Name == n })
	})
}

// done prints the result and what is left to do.
func (im *importSrc) done(ctx context.Context, w io.Writer, took time.Duration) {
	var n int64
	for _, pt := range im.m.Parts {
		n += pt.Bytes
	}
	line, startCmd := "imported "+im.m.Name, "vmchamp scratch"+machineOpt(im.m.Name)
	var p *project.Project
	if !im.m.Scratch {
		p = project.At(im.pl.Dir)
		line += " to " + tildePath(im.pl.Dir)
		startCmd = "vmchamp start" + hereOpt(p)
	}
	fmt.Fprintln(w, line+ui.Aside(ui.Bytes(n)+" in "+ui.Dur(took)))
	if p != nil && !im.m.NoDir {
		if msg := gitPending(ctx, p); msg != "" {
			ui.Problem(w, ui.KindWarning, msg, fmt.Sprintf("ls -la %s · look before you use git there", shellWord(filepath.Join(p.Dir, ".git", "hooks"))))
		}
	}
	ui.Hint(w, "%s builds the machine", ui.Cyan(startCmd))
	if l := im.s.Auth; len(l) > 0 {
		ui.Problem(w, ui.KindHint, "the logins ("+strings.Join(l, ", ")+") are not set up here", "vmchamp auth --help")
	}
}
