package main

// vmchamp auth ssh: vmchamp's own ssh agent (package sshagent). auth = ssh
// gives a machine the keys of its setting ssh_keys only, through a proxy
// its bridge serves; the machine's ssh entry forwards that proxy's socket
// (ForwardAgent <socket>). The keys live in an OpenSSH ssh-agent of
// vmchamp's (per setup, in the runtime dir: gone with a reboot); ssh-add
// loads them and asks for their passphrases, vmchamp never reads one.
// A start loads the keys its machine needs; vmchamp auth ssh load all.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/sshagent"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

var sshCommands = []string{"status", "add", "rm", "load", "unload"}

var sshSubDescs = map[string]string{
	"status": "show the vmchamp ssh agent, its keys and the machines that use them",
	"add":    "give the project machine a key: auth ssh add ~/.ssh/KEY",
	"rm":     "take a key from the project machine",
	"load":   "load every key into the vmchamp ssh agent (after a reboot)",
	"unload": "take every key out of the vmchamp ssh agent now",
}

// sshAgentDir is the dir of vmchamp's agent and the machines' proxy
// sockets: in the setup's AuthDir (runtime dir, 0700).
func sshAgentDir() (string, error) { return authFile("ssh") }

// sshUpstream is vmchamp's agent of this setup.
func sshUpstream() (sshagent.Upstream, error) {
	dir, err := sshAgentDir()
	return sshagent.Upstream{Dir: dir}, err
}

// sshRecords are the keys of vmchamp auth ssh: a file each in the setup's
// config dir (no secret).
func sshRecords() (sshagent.Records, error) {
	dir, err := project.ConfigDir()
	return sshagent.Records{Dir: filepath.Join(dir, "ssh-keys")}, err
}

// sshMachineSock is the socket of machine name's proxy.
func sshMachineSock(name string) (string, error) {
	dir, err := sshAgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "m-"+name+".sock"), nil
}

// agentFwd is the agent a machine's ssh entry forwards: the socket of its
// proxy of vmchamp's (auth = ssh); "" none. Never the host's own agent.
type agentFwd struct{ sock string }

// agentFor is p's agentFwd by its settings s.
func agentFor(p *project.Project, s *settings.Settings) agentFwd {
	if s != nil && s.AuthSSH() {
		if sock, err := sshMachineSock(p.Name); err == nil {
			return agentFwd{sock: sock}
		}
	}
	return agentFwd{}
}

// sshAddHints are the hints after auth add ssh: a machine without keys.
// They go to r.
func sshAddHints(r *authReport, p *project.Project, s *settings.Settings) {
	if s.AuthSSH() && len(s.SSHKeys) == 0 {
		r.add(ui.KindHint, "it has no key of the vmchamp ssh agent yet: "+ui.Cyan("vmchamp auth ssh add"+machineOpt(p.Name)+" ~/.ssh/KEY"), "")
	}
}

// sshAllowed are the keys machine p may use now: its settings' ssh_keys
// with auth = ssh, each with its record (a key without one is left out).
func sshAllowed(p *project.Project) ([]sshagent.Allowed, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	s, err := settings.Load(path)
	if err != nil || s == nil || !s.AuthSSH() {
		return nil, err
	}
	recs, err := sshRecords()
	if err != nil {
		return nil, err
	}
	var al []sshagent.Allowed
	for _, k := range s.Keys() {
		if rec, err := recs.Get(k.Name); err == nil {
			al = append(al, sshagent.Allowed{Record: rec, Confirm: k.Confirm})
		}
	}
	return al, nil
}

// serveSSHAgent serves p's proxy of vmchamp's agent until ctx ends, also
// without auth = ssh yet: an auth add ssh while the bridge runs needs no
// new bridge. The keys are read at each connection (none without auth =
// ssh). It is the Codes that vmchamp-confirm answers, nil if it serves
// none.
func serveSSHAgent(ctx context.Context, p *project.Project, desk *bridge.Desktop, say func(string, ...any)) *sshagent.Codes {
	up, err := sshUpstream()
	if err != nil {
		say("ssh agent: %v", err)
		return nil
	}
	// x/crypto's agent server logs each refusal ("agent 17: refused by
	// vmchamp") with the standard logger; the proxy says them itself.
	log.SetFlags(0)
	log.SetOutput(agentLogFilter{say})
	sock, err := sshMachineSock(p.Name)
	if err != nil {
		say("ssh agent: %v", err)
		return nil
	}
	l, err := sshagent.Listen(sock)
	if err != nil {
		say("ssh agent: %v", err)
		return nil
	}
	// In the runtime dir, as the socket: a reboot inside the machine ends
	// this bridge and starts a new one, which must not start the limits
	// over.
	guard := &sshagent.Guard{Machine: p.Name, File: strings.TrimSuffix(sock, ".sock") + ".confirm", Log: say, Notice: sshLockNotice(say)}
	codes := &sshagent.Codes{Guard: guard}
	ask := &sshagent.Asker{
		Notice: func(title, body string) (func(), bool) {
			end, way, why := desk.Question(title, body)
			if way == bridge.NoticeNone {
				say("ssh agent: the question reached nobody: %s", why)
				return nil, false
			}
			return end, true
		},
		Codes: codes,
		Log:   say,
	}
	px := &sshagent.Proxy{
		Machine:  p.Name,
		Upstream: up,
		Keys:     func() ([]sshagent.Allowed, error) { return sshAllowed(p) },
		Confirm:  ask.Confirm,
		HostName: knownHostName,
		Log:      say,
		Guard:    guard,
	}
	ask.Late = px.Late
	go func() {
		defer os.Remove(sock)
		if err := px.Serve(ctx, l); err != nil {
			say("ssh agent: %v", err)
		}
	}()
	say("ssh agent: serving %s", sock)
	return codes
}

// sshLockNotice is how the bridge tells the user that a lockout began
// (sshagent.Guard.Notice): a notice that is not urgent, on a Desktop of
// its own, so each replaces the one of the lockout before and no notice
// of the machine (vmchamp-notify) takes its place. It does not wait for
// the desktop. Tests replace it.
var sshLockNotice = func(say func(string, ...any)) func(title, body string) {
	desk := bridge.NewDesktop()
	return func(title, body string) {
		go func() {
			if way, why := desk.Notice(title, body); way == bridge.NoticeNone {
				say("ssh agent: the notice of the lockout reached nobody: %s", why)
			}
		}()
	}
}

// knownHostName names a host key by the user's known_hosts (and the
// system's): the first plain host name of a line with that key, "" if
// none (hashed lines name none). Only read.
func knownHostName(pk ssh.PublicKey) string {
	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"))
	}
	files = append(files, "/etc/ssh/ssh_known_hosts")
	want := pk.Marshal()
	for _, f := range files {
		if n := knownHostIn(f, want); n != "" {
			return n
		}
	}
	return ""
}

// knownHostIn is knownHostName for one file; key is the marshaled key.
func knownHostIn(path string, key []byte) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 8<<20 {
		return ""
	}
	for len(b) > 0 {
		_, hosts, pk, _, rest, err := ssh.ParseKnownHosts(b)
		if err != nil {
			return ""
		}
		b = rest
		if !slices.Equal(pk.Marshal(), key) {
			continue
		}
		for _, h := range hosts {
			if strings.HasPrefix(h, "|") || strings.ContainsAny(h, "*?!") {
				continue
			}
			// The name goes into a notice: a line with control or blank
			// characters names no host.
			if strings.ContainsFunc(h, func(r rune) bool { return !unicode.IsPrint(r) || ui.Blank(r) }) {
				continue
			}
			return strings.Trim(strings.SplitN(h, "]:", 2)[0], "[")
		}
	}
	return ""
}

// sshFlags are vmchamp auth ssh's own flags.
type sshFlags struct {
	confirm *bool
	name    *string
}

func addSSHFlags(fl *flag.FlagSet) sshFlags {
	return sshFlags{
		confirm: fl.Bool("confirm", false, "ssh add: ask before each use of the key"),
		name:    fl.String("name", "", "ssh add: the name of the key (default: its file name)"),
	}
}

// sshCmd is vmchamp auth ssh [status|add|rm|load|unload].
func sshCmd(ctx context.Context, w io.Writer, fl *flag.FlagSet, machine string, f sshFlags, pos []string) error {
	sub := "status"
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
	}
	if !slices.Contains(sshCommands, sub) {
		commandError(fl.Name()+" ssh", "want one of %s", strings.Join(sshCommands, ", "))
	}
	if sub != "add" && (*f.confirm || *f.name != "") {
		commandError(fl.Name()+" ssh", "--confirm and --name are options of add: vmchamp auth ssh add --confirm ~/.ssh/KEY")
	}
	if machine != "" && sub != "add" && sub != "rm" {
		commandError(fl.Name()+" ssh", "-m is an option of add and rm: vmchamp auth ssh add -m NAME ~/.ssh/KEY")
	}
	switch sub {
	case "add":
		if len(pos) != 1 {
			commandError(fl.Name()+" ssh", "add takes one key file, as in: vmchamp auth ssh add ~/.ssh/id_ed25519")
		}
		return sshAdd(ctx, w, machine, pos[0], *f.name, *f.confirm)
	case "rm":
		if len(pos) != 1 {
			commandError(fl.Name()+" ssh", "rm takes the name of a key, as in: vmchamp auth ssh rm id_ed25519")
		}
		return sshRm(ctx, w, machine, pos[0])
	}
	if len(pos) != 0 {
		commandError(fl.Name()+" ssh", "%s takes no arguments", sub)
	}
	switch sub {
	case "load":
		return sshLoadAll(ctx, w)
	case "unload":
		return sshUnload(w)
	}
	var r authReport
	if err := sshOwnStatus(ctx, w, &r); err != nil {
		return err
	}
	r.write(w)
	return nil
}

// keyNameOf is a key name from a key file's name: id_ed25519, github, ...
// (lower case; other characters become -).
func keyNameOf(path string) string {
	n := strings.ToLower(filepath.Base(path))
	n = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, n)
	n = strings.TrimLeft(n, "-_")
	if len(n) > settings.MaxSSHKeyName {
		n = n[:settings.MaxSSHKeyName]
	}
	return n
}

// sshAdd is vmchamp auth ssh add [-m NAME] [--name N] [--confirm] FILE:
// records the key (its fingerprint pinned), loads it into vmchamp's agent
// (ssh-add asks for the passphrase) and gives it to the project's
// machine: ssh_keys, and auth = ssh.
func sshAdd(ctx context.Context, w io.Writer, machine, file, name string, confirm bool) error {
	p, err := target(ctx, machine)
	if err != nil {
		return err
	}
	spath, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(spath)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("%s has no settings yet: %s first", p.Name, ui.Cyan(setupCommand(p)))
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is no key file", abs)
	}
	if strings.HasSuffix(abs, ".pub") {
		return fmt.Errorf("%s is a public key: give the private key beside it (%s)", abs, strings.TrimSuffix(abs, ".pub"))
	}
	if name == "" {
		name = keyNameOf(abs)
	}
	if err := settings.CheckSSHKeyName(name); err != nil {
		return fmt.Errorf("%w: give one with --name", err)
	}
	if err := sshKeyPathOK(abs); err != nil {
		return err
	}
	pk, err := sshagent.PublicKey(abs)
	if err != nil {
		return err
	}
	recs, err := sshRecords()
	if err != nil {
		return err
	}
	rec := sshagent.Record{Name: name, Path: abs, Fingerprint: sshagent.Fingerprint(pk)}
	old, err := recs.Get(name)
	switch {
	case errors.Is(err, sshagent.ErrNoRecord):
	case err != nil:
		return err
	case old.Path != rec.Path || old.Fingerprint != rec.Fingerprint:
		return fmt.Errorf("a key %s is there already: %s · %s\n  take another name with --name, or %s first",
			name, old.Path, old.Fingerprint, ui.Cyan("vmchamp auth ssh rm "+name)+" on every machine")
	}
	all, err := recs.All()
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(all, func(o sshagent.Record) bool { return o.Fingerprint == rec.Fingerprint && o.Name != name }); i >= 0 {
		return fmt.Errorf("that key is there already as %s: %s", all[i].Name, ui.Cyan("vmchamp auth ssh add"+machineOpt(p.Name)+" --name "+all[i].Name+" "+file))
	}
	if err := recs.Put(rec); err != nil {
		return err
	}
	if !slices.ContainsFunc(all, func(o sshagent.Record) bool { return o.Name == name }) {
		all = append(all, rec)
	}
	up, err := sshUpstream()
	if err != nil {
		return err
	}
	loadErr := error(nil)
	if !up.Loaded()[rec.Fingerprint] {
		loadErr = up.Load(ctx, rec, all, sshKeyPathOK, os.Stdin, os.Stderr, os.Stderr)
	}
	s.SetSSHKey(settings.SSHKey{Name: name, Confirm: confirm})
	if !s.AuthSSH() {
		s.Auth = append(s.Auth, "ssh")
		slices.Sort(s.Auth)
	}
	if err := saveSettings(p, s); err != nil {
		return err
	}
	aside := "fingerprint " + rec.Fingerprint
	if confirm {
		aside += " · asks before each use"
	}
	fmt.Fprintf(w, "added key %s to %s%s\n", ui.Bold(name), ui.Bold(p.Name), ui.Aside(aside))
	fmt.Fprintf(w, "%s\n", ui.Dim("  the next "+ui.Cyan("vmchamp start"+hereOpt(p))+" writes the agent into its ssh entry, no restart"))
	if loadErr != nil {
		ui.Warn(w, "not loaded into the vmchamp ssh agent: %v", loadErr)
		fmt.Fprintf(w, "  %s\n", ui.Cyan("vmchamp auth ssh load"))
	}
	return nil
}

// sshRm is vmchamp auth ssh rm [-m NAME] KEY: takes key from the project's
// machine; a key no machine has any more is forgotten and unloaded
// (sshForget), also one that no machine had before.
func sshRm(ctx context.Context, w io.Writer, machine, name string) error {
	if err := settings.CheckSSHKeyName(name); err != nil {
		return err
	}
	p, err := target(ctx, machine)
	if err != nil {
		return err
	}
	spath, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(spath)
	if err != nil {
		return err
	}
	// What became of the key itself, once no machine has it.
	forgot := func(none string) string {
		forgotten, warns := sshForget([]string{name})
		defer printSSHWarnings(w, warns)
		switch {
		case len(forgotten) == 0:
			return ""
		case len(warns) > 0:
			return none + ": forgotten"
		}
		return none + ": forgotten and out of the vmchamp ssh agent"
	}
	if s == nil || !s.DropSSHKey(name) {
		// A key left behind by a machine that is gone.
		if aside := forgot("no machine had it"); aside != "" {
			fmt.Fprintf(w, "removed key %s%s\n", ui.Bold(name), ui.Aside(aside))
			return nil
		}
		fmt.Fprintf(w, "%s has no key %s\n", p.Name, name)
		return nil
	}
	if err := saveSettings(p, s); err != nil {
		return err
	}
	aside := "at once"
	if a := forgot("no machine has it now"); a != "" {
		aside += " · " + a
	}
	fmt.Fprintf(w, "removed key %s from %s%s\n", ui.Bold(name), ui.Bold(p.Name), ui.Aside(aside))
	return nil
}

// sshSettingsFiles are this setup's settings files, each with the
// project dir its header names ("" if none).
func sshSettingsFiles() (map[string]string, error) {
	dir, err := project.ConfigDir()
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(filepath.Join(dir, "projects"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), project.SettingsExt) {
			continue
		}
		path := filepath.Join(dir, "projects", e.Name())
		out[path] = headerDir(path)
	}
	return out, nil
}

// headerLine finds the project dir in a settings file's first line.
var headerLine = regexp.MustCompile(`^# vmchamp setup for (/.*); change it with: vmchamp setup$`)

// headerDir is the project dir a settings file's header names, "" if none.
func headerDir(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 8<<10))
	if !sc.Scan() {
		return ""
	}
	if m := headerLine.FindStringSubmatch(sc.Text()); m != nil {
		return m[1]
	}
	return ""
}

// sshKeyUsers are the settings files whose ssh_keys have key name.
func sshKeyUsers(name string) ([]string, error) {
	files, err := sshSettingsFiles()
	if err != nil {
		return nil, err
	}
	var used []string
	for path := range files {
		s, err := settings.Load(path)
		if err != nil || s == nil {
			continue
		}
		if slices.ContainsFunc(s.Keys(), func(k settings.SSHKey) bool { return k.Name == name }) {
			used = append(used, path)
		}
	}
	slices.Sort(used)
	return used, nil
}

// sshKeyPathOK refuses a key file a machine could change: one inside a
// project dir of this setup, a mount of a machine (vmchamp's config's or
// a project's), vmchamp's data (the machines' homes), or with a dir on its
// way that others may write to.
func sshKeyPathOK(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if err := ownedPath(real); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	var dirs []string
	if d, err := project.DataDir(); err == nil {
		dirs = append(dirs, d)
	}
	for _, e := range globalMounts {
		dirs = append(dirs, expandHome(e.Path, home))
	}
	files, err := sshSettingsFiles()
	if err != nil {
		return err
	}
	for path, dir := range files {
		if dir != "" {
			dirs = append(dirs, dir)
		}
		s, err := settings.Load(path)
		if err != nil || s == nil {
			continue
		}
		for _, e := range s.MountEntries() {
			dirs = append(dirs, expandHome(e.Path, home))
		}
	}
	for _, d := range dirs {
		rd, err := filepath.EvalSymlinks(d)
		if err != nil {
			rd = filepath.Clean(d)
		}
		if under(real, rd) {
			return fmt.Errorf("%s is in %s, which a machine has: it could swap the key file · keep keys outside of the folders of machines (as in ~/.ssh)", path, d)
		}
	}
	return nil
}

// expandHome is path with a leading ~ as home (mounts' paths may have it).
func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

// under tells whether path is dir or in it.
func under(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// agentLogFilter is the bridge's standard logger: the agent server's
// lines go (the proxy logs them in its words), any other line to say.
type agentLogFilter struct{ say func(string, ...any) }

var agentServerLine = regexp.MustCompile(`^agent \d+: `)

func (f agentLogFilter) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	if !agentServerLine.MatchString(line) {
		f.say("%s", line)
	}
	return len(b), nil
}
