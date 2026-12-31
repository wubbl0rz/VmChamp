package main

// vmchamp fork copies a project to the vmchamp on another host over ssh
// (package fork), or into a directory on this one (forkdir.go). Hidden for
// now: not in the overview, nor offered as a command in completion.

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

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

type forkOpts struct {
	noDir, yes bool
	vmchamp    string
	save, from string
	name       string // the copy's, "": as each form has it
	machine    *string
}

func forkFlags() (*forkOpts, *flag.FlagSet) {
	o := &forkOpts{}
	fl := newFlags("fork")
	fl.StringVar(&o.from, "from", "", "set up the project of `FILE` here")
	fl.BoolVar(&o.noDir, "no-dir", false, "leave the directory out; the target has it already")
	fl.StringVar(&o.name, "name", "", "name the copy `NEW`")
	fl.StringVar(&o.save, "save", "", "write to `FILE` (new, or a directory), not to a host")
	fl.BoolVar(&o.yes, "yes", false, "do not ask")
	fl.BoolVar(&o.yes, "y", false, "")
	fl.StringVar(&o.vmchamp, "vmchamp", "vmchamp", "run vmchamp at `PATH` on the target")
	o.machine = machineFlag(fl)
	return o, fl
}

// splitTarget splits [user@]host:DIR as scp writes it (IPv6 in brackets)
// into the ssh host and the remote directory as written (resolved there
// by fork.ResolveDir).
func splitTarget(s string) (host, dir string, err error) {
	want := fmt.Errorf("%q: want [USER@]HOST:DIR, as scp takes it", s)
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

// isHostTarget tells HOST:DIR from a directory on this host as scp does: a
// colon before the first slash is a host's (./a:b is a directory).
func isHostTarget(s string) bool {
	i := strings.IndexAny(s, ":/")
	return i >= 0 && s[i] == ':'
}

// forkMisuse is why the options given and the words rest are none of
// fork's four forms (to DIR, to HOST:DIR, --save FILE, --from FILE [DIR]),
// "" if they are one.
func forkMisuse(given map[string]bool, o *forkOpts, rest []string) string {
	unfit := func(form string, names ...string) string {
		for _, n := range names {
			if given[n] || n == "machine" && given["m"] {
				return "--" + n + " does not go with " + form
			}
		}
		return ""
	}
	switch {
	case given["save"] && given["from"]:
		return "--save writes a file, --from reads one: only one of them"
	case given["save"] && o.save == "":
		return "--save: name the file"
	case given["from"] && o.from == "":
		return "--from: name the file"
	case given["save"] && len(rest) > 0:
		return "--save writes a file here: leave " + rest[0] + " out"
	case given["save"]:
		return unfit("--save", "vmchamp", "name")
	case given["from"] && len(rest) > 1:
		return "--from takes one directory at most, after the file"
	case given["from"]:
		return unfit("--from", "machine", "no-dir", "vmchamp")
	case len(rest) == 0 && given["name"]:
		return unfit("a copy on this host", "vmchamp") // a scratch machine's (forkDir)
	case len(rest) != 1:
		return "say where it goes: DIR, [USER@]HOST:DIR, or --save FILE; or --from FILE"
	case !isHostTarget(rest[0]):
		return unfit("a directory on this host", "vmchamp")
	}
	return ""
}

// forkBadName is why name cannot be a copy's here, "" if it can.
func forkBadName(name string) string {
	if !project.ValidName(name) {
		return fmt.Sprintf("%q is not a name (a-z, 0-9, - and _, at most 32)", name)
	}
	return project.ReservedWhy(name)
}

// forkCmd is "vmchamp fork [options] [-m NAME|DIR] [USER@]HOST:DIR", with
// a DIR on this host (forkDir), with --save FILE into a file (forkSave),
// with --from FILE [DIR] out of one (forkFrom).
func forkCmd(ctx context.Context, args []string) error {
	o, fl := forkFlags()
	rest := parseInterspersed(fl, args)
	given := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if len(rest) == 2 && !given["save"] && !given["from"] {
		oldMachineArg(ctx, "fork", rest[0], rest[1:])
	}
	if why := forkMisuse(given, o, rest); why != "" {
		commandError("fork", "%s", why)
	}
	if given["name"] {
		if why := forkBadName(o.name); why != "" {
			commandError("fork", "--name: %s", why)
		}
	}
	again := func(flag string) string {
		words := []string{"vmchamp", "fork"}
		for _, a := range args {
			words = append(words, shellWord(a))
		}
		return ui.Cyan(strings.Join(append(words, flag), " "))
	}
	switch {
	case given["save"]:
		return forkSave(ctx, o)
	case given["from"]:
		return forkFrom(ctx, o.from, strings.Join(rest, ""), o.name, o.yes)
	case len(rest) == 0 || !isHostTarget(rest[0]):
		return forkDir(ctx, o, strings.Join(rest, ""), again)
	}
	arg, to := *o.machine, rest[0]
	host, dirRaw, err := splitTarget(to)
	if err != nil {
		commandError("fork", "%v", err)
	}
	p, err := forkProject(ctx, arg)
	if err != nil {
		return err
	}
	if p.Dir == "" && dirRaw != "" {
		commandError("fork", "%s is a scratch machine: leave the directory out (%s)", p.Name, host+":")
	}
	if p.Dir != "" && dirRaw == "" {
		commandError("fork", "name the project directory on %s, after the colon: %s", host, host+":~/src/"+filepath.Base(p.Dir))
	}
	if p.Dir == "" && o.noDir {
		commandError("fork", "--no-dir: a scratch machine has no directory")
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err := forkStopped(os.Stdout, p, m, err); err != nil {
		return err
	}
	src, err := forkSource(p, dirRaw, o.noDir)
	if err != nil {
		return err
	}
	src.keepKeys(p)
	if !o.noDir {
		src.git = gitPending(ctx, p)
	}
	src.rename(o.name)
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
		// Without a terminal fork asked nothing: it has --yes by now.
		return ui.Confirm(ctx, stdin, os.Stdout, q, false)
	}
	r, err := forkReach(ctx, os.Stdout, host, o, ask, func(vmchamp string) (fork.Reply, error) {
		return forkSend(ctx, host, vmchamp, p, src, start)
	})
	if errors.Is(err, errNotInstalled) {
		fmt.Println("nothing forked" + ui.Aside(host+" has no vmchamp"))
		return nil
	}
	if err != nil {
		return err
	}
	total := src.bytes()
	dir := ui.Clean(r.Dir) // the target's text: no escapes
	line := "forked " + p.Name + " to " + host
	if dir != "" {
		line += ":" + dir
	}
	line += src.as()
	fmt.Println(line + ui.Aside(ui.Bytes(total)+" in "+ui.Dur(time.Since(start))))
	startCmd := "vmchamp start" + machineOpt(dir)
	if src.m.Scratch {
		startCmd = "vmchamp scratch" + machineOpt(src.m.Name)
	}
	ui.Hint(os.Stdout, "on %s, %s builds the machine", host, ui.Cyan(startCmd))
	if left := src.leftOut(); left != "" {
		ui.Hint(os.Stdout, "%s left out: set them up on %s again", left, host)
	}
	src.loginsHint(os.Stdout, host)
	return nil
}

// forkProject is the project arg (-m) that fork copies, by its
// name also without a machine.
func forkProject(ctx context.Context, arg string) (*project.Project, error) {
	p := savedProject(arg)
	if p == nil || !project.ValidName(arg) {
		var err error
		if p, err = target(ctx, arg); err != nil {
			return nil, err
		}
	}
	if p.Dir != "" && !isDir(p.Dir) {
		return nil, fmt.Errorf("the directory of %s, %s, is gone: %s", p.Name, tildePath(p.Dir), ui.Cyan("vmchamp move"+machineOpt(p.Name)+" NEWDIR"))
	}
	return p, nil
}

// forkSend streams src to vmchamp on host over one ssh connection
// (stdin/stdout); ssh's own prompts go to the terminal, its messages to stderr.
func forkSend(ctx context.Context, host, vmchamp string, p *project.Project, src *forkSrc, start time.Time) (fork.Reply, error) {
	cmd := exec.CommandContext(ctx, "ssh", forkSSHArgs(host, forkRemoteCmd(vmchamp, "internal fork-receive"))...)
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
			task.Print(func(w io.Writer) { fmt.Fprintln(w, forkNote(host, n)) })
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

// forkNote is a note n from the target on host, as printed: cleaned of
// escapes and control characters, which the target could send.
func forkNote(host, n string) string {
	return ui.Dim(host + ": " + ui.Clean(n))
}

// forkStopped refuses a running machine m: the home and directory must not
// change while they are sent. An engine that does not answer runs no
// container of p, so that is only a warning.
func forkStopped(w io.Writer, p *project.Project, m *engine.Machine, err error) error {
	var taken *takenError
	if err != nil && !errors.As(err, &taken) {
		ui.Warn(w, "cannot tell whether %s runs (%v): stop it first if it does", p.Name, err)
	}
	if m != nil && m.Alive() {
		return fmt.Errorf("%s is %s, its home must not change while it is copied: %s", p.Name, m.State, ui.Cyan("vmchamp stop"+machineOpt(p.Name)))
	}
	return nil
}

// forkError turns Send's err (and ssh's exit werr) into fork's message.
func forkError(err, werr error, host, vmchamp string) error {
	var re *fork.RemoteError
	switch {
	case errors.As(err, &re) && re.Fix != "": // the target's text: no escapes
		return fmt.Errorf("%s: %s", ui.Clean(re.Msg), ui.Clean(re.Fix)+" · on "+host)
	case errors.As(err, &re):
		return errors.New(ui.Clean(re.Msg))
	case errors.Is(err, fork.ErrNoReceiver):
		var xe *exec.ExitError
		switch {
		case errors.As(werr, &xe) && xe.ExitCode() == 127:
			return &forkMissingError{fmt.Sprintf("%s has no %s: install vmchamp there, or name it with --vmchamp", host, vmchamp)}
		case errors.As(werr, &xe) && xe.ExitCode() == 2:
			return fmt.Errorf("%s has an older vmchamp, without fork: %s", host, forkUpgrade(host, vmchamp))
		case errors.As(werr, &xe) && xe.ExitCode() == 255:
			// ssh's own failure: ssh said why above.
			return fmt.Errorf("ssh to %s failed", host)
		}
		return fmt.Errorf("%s did not answer as vmchamp: is %s there vmchamp?", host, vmchamp)
	}
	return err
}

// forkSrc is what fork sends: the manifest, the parts' trees, and what the
// question shows.
type forkSrc struct {
	m        *fork.Manifest
	trees    map[string]string // part → its dir here
	stats    map[string]fork.Stats
	s        *settings.Settings
	dir      string // the project directory here, "" scratch
	groups   []string
	features []string
	git      string // gitPending: entries of .git that go along unchecked
	file     bool   // into a file (--save), not to another host
	local    bool   // into a directory on this host (forkDir)
	was      string // the project's name here; m.Name is the copy's
	// local: the mounts that go along, why others do not, and the record
	// of their real paths for the copy (takeMounts).
	mounts     []mounts.Entry
	mountsLeft []string
	reals      mounts.Reals
}

// keepKeys leaves the ssh_keys out of what is sent to another host: its
// vmchamp agent may have another key of the name, which nobody there gave.
func (f *forkSrc) keepKeys(p *project.Project) {
	sent := *f.s
	sent.Mounts, sent.Devices, sent.SSHKeys = "", "", nil
	f.m.Settings = string(sent.Format(settingsWhere(p)))
}

// rename gives the copy the name name, "": the project's. The target
// writes it into the settings (placeOf).
func (f *forkSrc) rename(name string) {
	if name != "" {
		f.m.Name = name
	}
}

// as is " as NAME" for the result if the copy has another name.
func (f *forkSrc) as() string {
	if f.m.Name == f.was {
		return ""
	}
	return " as " + f.m.Name
}

func (f *forkSrc) bytes() int64 {
	var n int64
	for _, pt := range f.m.Parts {
		n += pt.Bytes
	}
	return n
}

// forkSource collects what fork sends to dirRaw (as written after host:):
// settings, rules, the global groups and own features they use, and the parts
// (home, and directory unless noDir). Unreadable files are refused here, with
// the fix.
func forkSource(p *project.Project, dirRaw string, noDir bool) (*forkSrc, error) {
	sp, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	sb, err := os.ReadFile(sp)
	if err != nil {
		return nil, fmt.Errorf("%s has no settings to copy: %s", p.Name, setupCommand(p))
	}
	s, err := settings.Parse(sb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", sp, err, setupCommand(p))
	}
	f := &forkSrc{s: s, dir: p.Dir, was: p.Name, trees: map[string]string{}, stats: map[string]fork.Stats{}}
	// Mounts and devices are this host's paths and USB ids: on the target
	// they are mostly not there (a missing mount dir fails start), so they
	// stay here; the user sets them up there again.
	sent := *s
	sent.Mounts, sent.Devices = "", ""
	f.m = &fork.Manifest{Version: version.String(), Name: p.Name, Scratch: p.Dir == "", Dir: dirRaw, NoDir: noDir,
		User: p.User, Settings: string(sent.Format(settingsWhere(p)))}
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
		st, err := fork.MeasurePart(name, dir)
		if err != nil {
			return err
		}
		if len(st.Unreadable) > 0 {
			return fmt.Errorf("you cannot read %s in %s (%s)", cleanNames(st.Unreadable), tildePath(dir), fix)
		}
		f.m.Parts = append(f.m.Parts, fork.Part{Name: name, Bytes: st.Bytes, Files: st.Files})
		f.trees[name], f.stats[name] = dir, st
		return nil
	}
	if p.Dir != "" && !noDir {
		if err := add(fork.PartDir, p.Dir, "files of another user"); err != nil {
			return nil, err
		}
	}
	if home := keptHome(p); home != "" {
		if err := add(fork.PartHome, home, "made as root in the machine? sudo chown -R "+p.User+" ~ there fixes it"); err != nil {

			return nil, err
		}
	}
	return f, nil
}

// logins are the tools whose login in the home fork leaves out (the
// files are there, or the machine gets the tool's login from vmchamp
// auth): "Claude Code", "Codex".
func (f *forkSrc) logins() []string {
	left := f.stats[fork.PartHome].Left
	var out []string
	if f.local {
		// vmchamp auth hands its logins to the copy too.
		left = slices.DeleteFunc(slices.Clone(left), func(l string) bool {
			return f.s.AuthClaude() && strings.HasPrefix(l, ".claude/") || f.s.AuthCodex() && strings.HasPrefix(l, ".codex/")
		})
	}
	if !f.local && f.s.AuthClaude() || slices.Contains(left, ".claude/.credentials.json") {
		out = append(out, "Claude Code")
	}
	if !f.local && f.s.AuthCodex() || slices.Contains(left, ".codex/auth.json") {
		out = append(out, "Codex")
	}
	return out
}

// loginsHint says after a fork that the logins left out are set up on
// host once again (with vmchamp auth, if the settings ask for its
// logins); nothing if none.
func (f *forkSrc) loginsHint(w io.Writer, host string) {
	l := f.logins()
	if len(l) == 0 {
		return
	}
	what := "the " + l[0] + " login stays here: set it up"
	if len(l) == 2 {
		what = "the " + l[0] + " and " + l[1] + " logins stay here: set them up"
	}
	fix := ""
	if f.s.AuthClaude() || f.s.AuthCodex() {
		fix = ui.Cyan("vmchamp auth") + ui.Aside("on "+host)
	}
	ui.Problem(w, ui.KindHint, what+" on "+host+" once", fix)
}

// leftOut names what of the settings fork leaves out ("mounts", "usb
// devices", both, or ""), for the line after it.
func (f *forkSrc) leftOut() string {
	var w []string
	if f.s.Mounts != "" && !f.local { // here takeMounts says it
		w = append(w, "mounts")
	}
	if f.s.Devices != "" {
		w = append(w, "usb devices")
	}
	if f.s.AuthSSH() && len(f.s.SSHKeys) > 0 && !f.local {
		w = append(w, "ssh keys")
	}
	if len(w) > 2 {
		return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
	}
	return strings.Join(w, " and ")
}

// cleanNames are file names a machine chose, each on its line's terms: a
// newline in one would pose as a line of vmchamp's.
func cleanNames(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = ui.Clean(n)
	}
	return strings.Join(out, ", ")
}

// show prints what is sent, for the question; to is host:DIR.
func (f *forkSrc) show(w io.Writer, to string) {
	fmt.Fprintf(w, "%s to %s\n", ui.Bold(f.was), to)
	var kv ui.KVList
	if f.m.Name != f.was {
		kv.Add("name", "%s", f.m.Name)
	}
	again := "left out: set them up there again"
	if f.local {
		again = "left out: set them up in the copy again"
	}
	size := func(name string) string {
		st := f.stats[name]
		return fmt.Sprintf("%s (%d %s)", ui.Bytes(st.Bytes), st.Files, plural(st.Files, "file"))
	}
	switch {
	case f.m.Scratch:
	case f.m.NoDir && f.file:
		kv.Add("project", "%s", f.dir+ui.Aside("not in the file (--no-dir)"))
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
	// Mounts and devices are left out (forkSource); the rest the machine
	// gets of the host there is the target's, not this one's.
	var mnts, devs []string
	entries, mountsAside := f.s.MountEntries(), again
	if f.local {
		entries, mountsAside = f.mounts, "go along"
		if slices.ContainsFunc(entries, func(e mounts.Entry) bool { return e.RW }) {
			mountsAside = "go along: both machines write in the rw ones"
		}
	}
	for _, e := range entries {
		mnts = append(mnts, e.String())
	}
	for _, d := range f.s.DeviceSpecs() {
		devs = append(devs, d.String())
	}
	if len(mnts) > 0 {
		kv.Add("mounts", "%s", strings.Join(mnts, ", ")+ui.Aside(mountsAside))
	}
	if len(devs) > 0 {
		kv.Add("usb devices", "%s", strings.Join(devs, ", ")+ui.Aside(again))
	}
	if f.s.AuthSSH() {
		if !f.local {
			kv.Add("ssh agent", "%s", "forwarded"+ui.Aside("the target's, in the machine there"))
		}
		var keys []string
		for _, k := range f.s.Keys() {
			keys = append(keys, k.Name)
		}
		if len(keys) > 0 {
			// The keys stay in this host's vmchamp agent.
			aside := "left out: add them there again"
			if f.local {
				// The grant only (the setting): the keys stay in the agent.
				keys, aside = f.s.SSHKeys, "go along"
			}
			kv.Add("ssh keys", "%s", strings.Join(keys, ", ")+ui.Aside(aside))
		}
	}
	if l := f.logins(); len(l) > 0 {
		aside := "left out: set up there once"
		if f.local {
			aside = "left out: log in again in the copy"
		}
		kv.Add("logins", "%s", strings.Join(l, ", ")+ui.Aside(aside))
	}
	if f.s.Clipboard != settings.ClipboardYes && !f.local {
		kv.Add("clipboard", "%s", f.s.Clipboard.String()+ui.Aside("the target's"))
	}
	if f.m.Rules != nil {
		kv.Add("rules", "%s", "yes")
	}
	if f.m.Custom != nil {
		kv.Add("custom setup", "%s", "yes")
	}
	// On this host the copy uses the same groups and features.
	if len(f.groups) > 0 && !f.local {
		kv.Add("groups", "%s", strings.Join(f.groups, ", ")+ui.Aside("global, added there"))
	}
	if len(f.features) > 0 && !f.local {
		kv.Add("features", "%s", strings.Join(f.features, ", ")+ui.Aside("yours, added there"))
	}
	kv.Write(w)
	var skipped []string
	for _, pt := range f.m.Parts {
		skipped = append(skipped, f.stats[pt.Name].Skipped...)
	}
	if len(skipped) > 0 {
		ui.Warn(w, "left out (sockets, fifos, devices): %s", cleanNames(skipped))
	}
	for _, l := range f.mountsLeft {
		ui.Warn(w, "%s", l)
	}
	if f.git != "" {
		where := "there"
		if f.local {
			where = "in the copy"
		}
		ui.Warn(w, "%s; they go along, and git %s runs them", f.git, where)
	}
}

// forkReceive is "vmchamp internal fork-receive", the receiving end on
// stdin/stdout. Errors go back in the stream for the source to print, not
// to stderr.
func forkReceive(ctx context.Context, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var got *fork.Manifest
	var pl *fork.Place
	err = fork.Receive(os.Stdin, os.Stdout, version.String(), func(m *fork.Manifest) (*fork.Place, error) {
		var err error
		got = m
		pl, err = forkPlace(m, home, forkMachines(ctx))
		return pl, err
	})
	if err != nil {
		os.Exit(1)
	}
	forkRemote(ctx, got, pl)
	return nil
}

// forkMachines lists this host's machines, for forkPlace.
func forkMachines(ctx context.Context) func() ([]engine.Machine, error) {
	return func() ([]engine.Machine, error) {
		mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
		defer cancel()
		ms, err, cerr := installedMachines(mctx)
		return ms, errors.Join(err, cerr)
	}
}

// forkPlace is where m goes on this host. Messages name this host
// fork.TargetMark, which the source replaces with the name the user gave.
func forkPlace(m *fork.Manifest, home string, machines func() ([]engine.Machine, error)) (*fork.Place, error) {
	// An older vmchamp sends the ssh_keys too (keepKeys).
	return placeOf(m, fork.TargetMark, "there", home, machines, func(s *settings.Settings) { s.SSHKeys = nil })
}

// placeOf is where m goes on this host, which the messages name host and
// there; adapt changes the settings before they are written.
func placeOf(m *fork.Manifest, host, there, home string, machines func() ([]engine.Machine, error), adapt func(*settings.Settings)) (*fork.Place, error) {
	if !project.ValidName(m.Name) || project.Reserved(m.Name) {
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
	// The engine socket is the source host's; start records this one's.
	// The name stays, whatever the directory is called here.
	s.Engine, s.EngineHost, s.Name = "", "", m.Name
	// The source's host paths and USB ids are not this host's (the
	// source leaves them out already).
	s.Mounts, s.Devices = "", ""
	adapt(s)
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
	for what, path := range map[string]string{"settings": pl.SettingsFile, "rules": pl.RulesFile, "custom setup": pl.CustomFile, "home": pl.HomeDir} {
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
		pl.Notes = append(pl.Notes, fmt.Sprintf("could not list its machines (%v): start says if one has the name %s", err, m.Name))
	}
	slices.Sort(pl.There)
	// Only a name that can be one: the note has a command to copy.
	if m.User != p.User && config.ValidUser(m.User) == nil {
		pl.Notes = append(pl.Notes, fmt.Sprintf("its machine user is %s, not %s: paths in the home that name /home/%s stay as they are · vmchamp self config user=%s %s changes it for every machine",
			p.User, m.User, m.User, m.User, there))
	}
	pl.RulesErrors = func(rules string, add []egress.Group, features map[string]string) []error {
		return forkRulesErrors(rules, s, pl.GroupsFile, pl.FeaturesDir, add, features)
	}
	return pl, nil
}

// forkRulesErrors are the errors netd here would find in rules for a
// machine of s, with vmchamp's groups, the global groups file, add, and
// every feature's groups (the user's in featuresDir and features).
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
