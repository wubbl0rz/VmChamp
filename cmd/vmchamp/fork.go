package main

// vmchamp fork: a project to another host, over ssh, to a vmchamp there
// (vmchamp internal fork-receive, package fork). The source stays as it
// is. Hidden for now: not in the overview nor the completion.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// forkOpts are fork's options.
type forkOpts struct {
	noDir, yes bool
	vmchamp    string
}

// forkFlags is fork's flag set and its options.
func forkFlags() (*forkOpts, *flag.FlagSet) {
	o := &forkOpts{}
	fl := newFlags("fork")
	fl.BoolVar(&o.noDir, "no-dir", false, "do not send the directory; it is on the target already")
	fl.BoolVar(&o.yes, "yes", false, "do not ask")
	fl.BoolVar(&o.yes, "y", false, "")
	fl.StringVar(&o.vmchamp, "vmchamp", "vmchamp", "run vmchamp at `PATH` on the target")
	return o, fl
}

// splitTarget splits fork's target, [user@]host:DIR as scp writes it
// (an IPv6 address in brackets), into the host for ssh and the directory
// there as written (fork.ResolveDir resolves it there).
func splitTarget(s string) (host, dir string, err error) {
	want := fmt.Errorf("%q: want [user@]host:DIR, the directory there after the colon (as scp takes it)", s)
	if i := strings.Index(s, "["); i >= 0 {
		j := strings.Index(s, "]")
		if j < i || !strings.HasPrefix(s[j+1:], ":") {
			return "", "", want
		}
		host, dir = s[:i]+s[i+1:j], s[j+2:]
	} else {
		var ok bool
		host, dir, ok = strings.Cut(s, ":")
		if !ok || strings.Contains(host, "/") {
			return "", "", want
		}
	}
	h := host[strings.LastIndex(host, "@")+1:]
	if h == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\n'\"\\") {
		return "", "", fmt.Errorf("%q is not a host", host)
	}
	return host, dir, nil
}

// forkCmd is vmchamp fork [options] <name | dir> <[user@]host:DIR>.
func forkCmd(ctx context.Context, args []string) error {
	o, fl := forkFlags()
	rest := parseInterspersed(fl, args)
	if len(rest) != 2 {
		commandError("fork", "want the project and where it goes: vmchamp fork <name | dir> <[user@]host:DIR>")
	}
	arg, to := rest[0], rest[1]
	host, dirRaw, err := splitTarget(to)
	if err != nil {
		commandError("fork", "%v", err)
	}
	p := savedProject(arg) // by its name also without a machine
	if p == nil || !project.ValidName(arg) {
		if p, err = target(ctx, arg); err != nil {
			return err
		}
	}
	if p.Dir != "" && !isDir(p.Dir) {
		return fmt.Errorf("%s's directory %s is not there: %s first if it moved", p.Name, p.Dir, ui.Cyan("vmchamp move "+shellWord(p.Name)+" <dir>"))
	}
	if p.Dir == "" && dirRaw != "" {
		commandError("fork", "%s is a scratch machine, it has no directory: %s (nothing after the colon)", p.Name, host+":")
	}
	if p.Dir != "" && dirRaw == "" {
		commandError("fork", "name the project's directory on %s, after the colon: %s", host, host+":~/src/"+filepath.Base(p.Dir))
	}
	if p.Dir == "" && o.noDir {
		commandError("fork", "--no-dir: a scratch machine has no directory")
	}
	// again is the command line with flag added.
	again := func(flag string) string {
		words := []string{"vmchamp", "fork"}
		for _, a := range args {
			words = append(words, shellWord(a))
		}
		return ui.Cyan(strings.Join(append(words, flag), " "))
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err := forkStopped(os.Stdout, p, m, err); err != nil {
		return err
	}
	src, err := forkSource(p, dirRaw, o.noDir)
	if err != nil {
		return err
	}
	src.show(os.Stdout, host+":"+dirRaw)
	if !o.yes {
		if !ui.Interactive() {
			return fmt.Errorf("no terminal to ask: %s", again("--yes"))
		}
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, "fork it?", false)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("nothing forked")
			return nil
		}
	}

	start := time.Now()
	ask := func(q string) (bool, error) {
		if !ui.Interactive() {
			return false, fmt.Errorf("%s has no vmchamp, and there is no terminal to ask whether to install this one there: %s", host, again("--yes"))
		}
		return ui.Confirm(ctx, stdin, os.Stdout, q, false)
	}
	r, err := forkReach(ctx, os.Stdout, host, o, ask, func(vmchamp string) (fork.Reply, error) {
		return forkSend(ctx, host, vmchamp, p, src, start)
	})
	if err != nil {
		return err
	}
	total := src.bytes()
	line := "forked " + p.Name + " to " + host
	if r.Dir != "" {
		line += ":" + r.Dir
	}
	fmt.Println(line + ui.Aside(ui.Bytes(total)+" in "+ui.Dur(time.Since(start))))
	startCmd := "vmchamp start " + shellWord(r.Dir)
	if src.m.Scratch {
		startCmd = "vmchamp scratch " + shellWord(p.Name)
	}
	ui.Hint(os.Stdout, "on %s, %s builds the machine; here %s stays as it was", host, ui.Cyan(startCmd), p.Name)
	return nil
}

// forkSend sends src, p's, to vmchamp (as --vmchamp names it) on host
// over one ssh connection, its stdin and stdout the stream; ssh's own
// prompts go to the terminal, its messages to stderr. start is fork's.
func forkSend(ctx context.Context, host, vmchamp string, p *project.Project, src *forkSrc, start time.Time) (fork.Reply, error) {
	remote := shq.Quote(vmchamp) + " internal fork-receive"
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "ServerAliveInterval=15", "--", host, remote)
	stderr := &notFoundFilter{w: os.Stderr}
	cmd.Stderr = stderr
	in, err := cmd.StdoutPipe()
	if err != nil {
		return fork.Reply{}, err
	}
	out, err := cmd.StdinPipe()
	if err != nil {
		return fork.Reply{}, err
	}
	if err := cmd.Start(); err != nil {
		return fork.Reply{}, fmt.Errorf("ssh: %w", err)
	}
	var task *ui.Task
	total := src.bytes()
	r, err := fork.Send(in, out, src.m, host, src.trees, func(r fork.Reply) {
		task = ui.NewTask(p.Name, start)
		for _, n := range r.Notes {
			task.Print(func(w io.Writer) { fmt.Fprintln(w, ui.Dim(host+": "+n)) })
		}
		if len(src.m.Parts) > 0 {
			task.Phase("sending")
		}
	}, func(n int64) {
		if task != nil {
			task.Detail(ui.Bytes(n) + " of " + ui.Bytes(total))
		}
	})
	out.Close()
	werr := cmd.Wait()
	stderr.Flush()
	if task != nil {
		task.Stop()
	}
	if err != nil {
		err = forkError(err, werr, host, vmchamp)
		if r.Proto > 0 && r.Proto < fork.Proto {
			err = fmt.Errorf("%w: %s", err, forkUpgrade(host, vmchamp)) // an older vmchamp there
		}
		return r, err
	}
	return r, nil
}

// forkStopped refuses p's machine m (ownVM's, err its error) if it
// runs: the home and the directory must not change while they go. An
// engine that does not answer runs no container of p: a warning on w.
func forkStopped(w io.Writer, p *project.Project, m *engine.Machine, err error) error {
	var taken *takenError
	if err != nil && !errors.As(err, &taken) {
		ui.Warn(w, "cannot tell whether %s runs (%v): stop it first if it does", p.Name, err)
	}
	if m != nil && m.Running() {
		return fmt.Errorf("%s is running, its home would change while it goes: %s", p.Name, ui.Cyan("vmchamp stop "+shellWord(p.Name)))
	}
	return nil
}

// forkError is what fork says of Send's error err, ssh's exit werr.
func forkError(err, werr error, host, vmchamp string) error {
	var re *fork.RemoteError
	switch {
	case errors.As(err, &re) && re.Fix != "":
		return fmt.Errorf("%s: %s", re.Msg, re.Fix+" · on "+host)
	case errors.As(err, &re):
		return errors.New(re.Msg)
	case errors.Is(err, fork.ErrNoReceiver):
		why := "the connection failed"
		var xe *exec.ExitError
		if errors.As(werr, &xe) && xe.ExitCode() == 127 {
			// forkReach may offer this vmchamp.
			return &forkMissingError{fmt.Sprintf("%s did not answer as vmchamp (no %s there); install or upgrade vmchamp there, or name it with --vmchamp", host, vmchamp)}
		} else if errors.As(werr, &xe) && xe.ExitCode() == 2 {
			return fmt.Errorf("%s did not answer as vmchamp (its vmchamp does not know fork (older)); install or upgrade vmchamp there, or name it with --vmchamp: %s", host, forkUpgrade(host, vmchamp))
		}
		return fmt.Errorf("%s did not answer as vmchamp (%s); install or upgrade vmchamp there, or name it with --vmchamp", host, why)
	}
	return err
}

// forkSrc is what fork sends of a project: the manifest, the trees of
// its parts, and what the question shows.
type forkSrc struct {
	m        *fork.Manifest
	trees    map[string]string // part → its dir here
	stats    map[string]fork.Stats
	s        *settings.Settings
	dir      string // the project directory here, "" scratch
	groups   []string
	features []string
}

// bytes is what the parts hold together.
func (f *forkSrc) bytes() int64 {
	var n int64
	for _, pt := range f.m.Parts {
		n += pt.Bytes
	}
	return n
}

// forkSource collects what fork sends of p to the directory dirRaw
// (as written after host:): its settings, rules, the global groups and
// own features they use, and the parts (its home, its directory unless
// noDir). Files it cannot read in a part are refused here, with the
// fix.
func forkSource(p *project.Project, dirRaw string, noDir bool) (*forkSrc, error) {
	sp, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	sb, err := os.ReadFile(sp)
	if err != nil {
		return nil, fmt.Errorf("%s has no settings to fork: %s", p.Name, setupCommand(p))
	}
	s, err := settings.Parse(sb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w (vmchamp setup writes it anew)", sp, err)
	}
	f := &forkSrc{s: s, dir: p.Dir, trees: map[string]string{}, stats: map[string]fork.Stats{}}
	f.m = &fork.Manifest{Version: version.String(), Name: p.Name, Scratch: p.Dir == "", Dir: dirRaw, NoDir: noDir,
		User: p.User, Settings: string(sb)}
	f.m.From, _ = os.Hostname()
	rp, err := p.RulesFile()
	if err != nil {
		return nil, err
	}
	gp, err := project.GroupsFile()
	if err != nil {
		return nil, err
	}
	fd, err := project.FeaturesDir()
	if err != nil {
		return nil, err
	}
	if cp, err := p.SafeCustomFile(); err != nil {
		return nil, err
	} else if b, err := os.ReadFile(cp); err == nil {
		c := string(b)
		f.m.Custom = &c
	}
	if b, err := os.ReadFile(rp); err == nil {
		r := string(b)
		f.m.Rules = &r
		gb, _ := os.ReadFile(gp)
		if f.m.Groups, err = fork.GlobalBlocks(string(gb), fork.UsedGroups(r)); err != nil {
			return nil, err
		}
		gs, _ := egress.ParseGroups([]byte(f.m.Groups), egress.OriginGlobal)
		for _, g := range gs {
			f.groups = append(f.groups, g.Name)
		}
		_, errs := egress.Parse(b, groupSources(s.Linux(), gp, fd))
		f.m.RulesErrors = len(errs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, n := range s.FeatureNames() {
		if b, err := os.ReadFile(filepath.Join(fd, n+guest.Ext)); err == nil {
			if f.m.Features == nil {
				f.m.Features = map[string]string{}
			}
			f.m.Features[n] = string(b)
			f.features = append(f.features, n)
		}
	}
	add := func(name, dir, fix string) error {
		st, err := fork.Measure(dir)
		if err != nil {
			return err
		}
		if len(st.Unreadable) > 0 {
			return fmt.Errorf("%s has what you cannot read, as %s (files of another user%s)", dir, strings.Join(st.Unreadable, ", "), fix)
		}
		f.m.Parts = append(f.m.Parts, fork.Part{Name: name, Bytes: st.Bytes, Files: st.Files})
		f.trees[name], f.stats[name] = dir, st
		return nil
	}
	if p.Dir != "" && !noDir {
		if err := add(fork.PartDir, p.Dir, ""); err != nil {
			return nil, err
		}
	}
	if home := keptHome(p); home != "" {
		if err := add(fork.PartHome, home, ", made in the machine as root?; in the machine: sudo chown -R "+p.User+" ~"); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// show prints what goes, for the question: to is where (host:DIR).
func (f *forkSrc) show(w io.Writer, to string) {
	fmt.Fprintf(w, "%s to %s\n", ui.Bold(f.m.Name), to)
	var kv ui.KVList
	size := func(name string) string {
		st := f.stats[name]
		return fmt.Sprintf("%s (%d %s)", ui.Bytes(st.Bytes), st.Files, plural(st.Files, "file"))
	}
	switch {
	case f.m.Scratch:
	case f.m.NoDir:
		kv.Add("project", "%s", f.dir+ui.Aside("there already (--no-dir), not sent"))
	default:
		kv.Add("project", "%s", f.dir+ui.Aside(size(fork.PartDir)+", goes along"))
	}
	if f.m.Part(fork.PartHome) != nil {
		kv.Add("home", "%s", size(fork.PartHome)+ui.Aside("ssh keys, tokens and shell history in it go too"))
	} else {
		kv.Add("home", "%s", "none yet")
	}
	kv.Add("settings", "%s", f.s.Backend+ui.Aside("network "+f.s.Network))
	if f.m.Rules != nil {
		kv.Add("rules", "%s", "yes")
	}
	if f.m.Custom != nil {
		kv.Add("custom setup", "%s", "yes")
	}
	if len(f.groups) > 0 {
		kv.Add("groups", "%s", strings.Join(f.groups, ", ")+ui.Aside("global, added there"))
	}
	if len(f.features) > 0 {
		kv.Add("features", "%s", strings.Join(f.features, ", ")+ui.Aside("yours, added there"))
	}
	kv.Write(w)
	var skipped []string
	for _, pt := range f.m.Parts {
		skipped = append(skipped, f.stats[pt.Name].Skipped...)
	}
	if len(skipped) > 0 {
		ui.Warn(w, "left out (sockets, fifos, devices): %s", strings.Join(skipped, ", "))
	}
}

// forkReceive is vmchamp internal fork-receive: the target's end, stdin
// and stdout the stream. Its errors go back in the stream (the source
// prints them): not again on stderr.
func forkReceive(ctx context.Context, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	machines := func() ([]engine.Machine, error) {
		mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
		defer cancel()
		ms, err, cerr := installedMachines(mctx)
		return ms, errors.Join(err, cerr)
	}
	err = fork.Receive(os.Stdin, os.Stdout, version.String(), func(m *fork.Manifest) (*fork.Place, error) {
		return forkPlace(m, home, machines)
	})
	if err != nil {
		os.Exit(1)
	}
	return nil
}

// forkPlace is where m goes on this host, whose user's home is home;
// machines lists the machines here. Its messages name this host
// fork.TargetMark, which the source says as the user named it (not
// this host's own name).
func forkPlace(m *fork.Manifest, home string, machines func() ([]engine.Machine, error)) (*fork.Place, error) {
	host := fork.TargetMark
	if !project.ValidName(m.Name) {
		return nil, fmt.Errorf("%q is not a machine name", m.Name)
	}
	var p *project.Project
	if m.Scratch {
		p = project.Scratch(m.Name)
	} else {
		dir, err := fork.ResolveDir(m.Dir, home)
		if err != nil {
			return nil, &fork.RemoteError{Msg: fmt.Sprintf("the directory on %s: %v", host, err)}
		}
		p = project.At(dir)
		p.Name = m.Name
	}
	s, err := settings.Parse([]byte(m.Settings))
	if err != nil {
		return nil, &fork.RemoteError{Msg: fmt.Sprintf("the settings do not fit %s (%v)", host, err)}
	}
	// The engine's socket is the source host's: start records this
	// one's. The name stays, whatever the directory is called here.
	s.Engine, s.EngineHost, s.Name = "", "", m.Name
	pl := &fork.Place{Host: host, Dir: p.Dir, Settings: string(s.Format(settingsWhere(p)))}
	for _, f := range []struct {
		dst *string
		get func() (string, error)
	}{{&pl.SettingsFile, p.SettingsFile}, {&pl.RulesFile, p.RulesFile}, {&pl.CustomFile, p.CustomFile}, {&pl.HomeDir, p.HomeDir},
		{&pl.GroupsFile, project.GroupsFile}, {&pl.FeaturesDir, project.FeaturesDir}, {&pl.Journals, project.ForkDir}} {
		if *f.dst, err = f.get(); err != nil {
			return nil, err
		}
	}
	for what, path := range map[string]string{"settings": pl.SettingsFile, "rules": pl.RulesFile, "home": pl.HomeDir} {
		if _, err := os.Lstat(path); err == nil {
			pl.There = append(pl.There, what)
		}
	}
	for _, n := range savedNames() {
		if n.name == m.Name && n.path != pl.SettingsFile {
			pl.NameTakenBy = n.owner
		}
	}
	ms, err := machines()
	if i := slices.IndexFunc(ms, func(mm engine.Machine) bool { return mm.Name == p.VM() }); i >= 0 {
		if who := takenBy(p, &ms[i]); who != "" {
			pl.NameTakenBy = who
		} else {
			pl.There = append(pl.There, "machine")
		}
	} else if err != nil {
		pl.Notes = append(pl.Notes, fmt.Sprintf("could not list all machines here (%v): start says if one has the name %s", err, m.Name))
	}
	slices.Sort(pl.There)
	if m.User != "" && m.User != p.User {
		pl.Notes = append(pl.Notes, fmt.Sprintf("the machine user here is %s, not %s: the home is mounted at /home/%s, paths in it that name /home/%s stay as they are. vmchamp self config user %s makes %s the user of every machine here: the first start of %s builds its machine so, and the next start of each other machine asks to replace it",
			p.User, m.User, p.User, m.User, m.User, m.User, m.Name))
	}
	pl.RulesErrors = func(rules string, add []egress.Group, features map[string]string) []error {
		return forkRulesErrors(rules, s, pl.GroupsFile, pl.FeaturesDir, add, features)
	}
	return pl, nil
}

// forkRulesErrors are the errors of rules as netd here would read them
// for a machine of s: with vmchamp's groups, the global groups file's
// and add, every feature's (the user's in featuresDir and those of
// features, the ones fork adds).
func forkRulesErrors(rules string, s *settings.Settings, groupsFile, featuresDir string, add []egress.Group, features map[string]string) []error {
	global, _, _ := egress.LoadGroupsFile(groupsFile, egress.OriginGlobal)
	global = append(global, add...)
	b, err := guest.Builtin()
	if err != nil {
		return []error{err}
	}
	u, _ := guest.LoadUserFeatures(featuresDir, b)
	for n, text := range features {
		if f, err := guest.ParseFeature(n, []byte(text)); err == nil {
			f.User = true
			u[n] = f
		}
	}
	srcs := []egress.GroupSource{
		egress.Shipped(distroGroups(), distroGroup(s.Linux())),
		egress.StaticSource(global...),
		egress.StaticSource(guest.FilterGroups(guest.CatalogWith(b, u))...),
	}
	_, errs := egress.Parse([]byte(rules), srcs)
	return errs
}
