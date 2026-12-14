package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/sshagent"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshKeyState is a recorded key as the status and load see it.
type sshKeyState struct {
	rec    sshagent.Record
	typ    string // ed25519, ...; "" if its .pub does not read
	loaded bool
	bad    error // its file is gone, swapped or in a machine's folder
}

// sshKeyStates are the recorded keys with their state.
func sshKeyStates() ([]sshKeyState, error) {
	recs, err := sshRecords()
	if err != nil {
		return nil, err
	}
	all, err := recs.All()
	if err != nil {
		return nil, err
	}
	up, err := sshUpstream()
	if err != nil {
		return nil, err
	}
	loaded := up.Loaded()
	var ks []sshKeyState
	for _, r := range all {
		k := sshKeyState{rec: r, loaded: loaded[r.Fingerprint]}
		pk, err := sshagent.PublicKey(r.Path)
		switch {
		case err != nil:
			k.bad = err
		case sshagent.Fingerprint(pk) != r.Fingerprint:
			k.typ = sshagent.KeyType(pk)
			k.bad = fmt.Errorf("%s %w", r.Path, sshagent.ErrReplaced)
		default:
			k.typ = sshagent.KeyType(pk)
			k.bad = sshKeyPathOK(r.Path)
		}
		ks = append(ks, k)
	}
	return ks, nil
}

// sshOwnStatus writes the part of vmchamp's own agent: a header with its
// state, the agent's socket and how questions are asked, the keys, the
// machines with auth = ssh; its problems go to r.
func sshOwnStatus(ctx context.Context, w io.Writer, r *authReport) error {
	ks, err := sshKeyStates()
	if err != nil {
		return err
	}
	up, err := sshUpstream()
	if err != nil {
		return err
	}
	alive := up.Alive()
	n := 0
	for _, k := range ks {
		if k.loaded {
			n++
		}
	}
	var state string
	switch {
	case len(ks) == 0:
		state = ui.Dim("no keys yet")
	case !alive:
		state = ui.Yellow("not running") + ui.Aside("its keys load at a start")
	case n == len(ks):
		state = ui.Green("agent ready") + ui.Aside(fmt.Sprintf("%d %s loaded", n, plural(n, "key")))
	default:
		state = ui.Yellow("agent ready") + ui.Aside(fmt.Sprintf("%d of %d keys loaded", n, len(ks)))
	}
	fmt.Fprintf(w, "%s  %s%s\n", ui.Bold("ssh"), state, ui.Aside("vmchamp's own agent, chosen keys"))
	var kv ui.KVList
	if alive {
		kv.Add("agent", "%s", up.Sock())
	}
	if len(ks) > 0 {
		ask := "notification with buttons, or code words"
		if err := askCanFunc(ctx); err != nil {
			ask = "code words only" + ui.Aside(strings.TrimPrefix(err.Error(), "the notifications here have no buttons: "))
		}
		kv.Add("confirm", "%s", ask)
	}
	kv.Write(w)
	if len(ks) > 0 {
		ui.Section(w, "keys")
		var rows [][]string
		for _, k := range ks {
			st := ui.Green("loaded")
			switch {
			case k.bad != nil:
				st = ui.Red("refused")
				fix := "vmchamp auth ssh rm " + k.rec.Name
				r.add(ui.KindError, "key "+k.rec.Name+": "+k.bad.Error(), fix)
			case !k.loaded:
				st = ui.Yellow("not loaded")
			}
			rows = append(rows, []string{k.rec.Name, cmpOr(k.typ, "-"), shortFP(k.rec.Fingerprint), st, k.rec.Path})
		}
		ui.Table(w, []string{"name", "type", "fingerprint", "state", "file"}, rows)
		if n < len(ks) {
			r.add(ui.KindHint, fmt.Sprintf("%d of %d keys not loaded · a start loads its machine's", len(ks)-n, len(ks)), "vmchamp auth ssh load")
		}
	}
	ams, err, cerr := authMachines(ctx, "ssh")
	if err != nil {
		return err
	}
	if cerr != nil {
		r.add(ui.KindWarning, "containers not listed: "+cerr.Error(), "")
	}
	if len(ams) == 0 {
		if len(ks) == 0 {
			r.add(ui.KindHint, "no machine has a key of vmchamp's agent yet", "vmchamp auth ssh add -m NAME ~/.ssh/KEY")
		}
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ui.Section(w, "machines")
	var rows [][]string
	for _, a := range ams {
		keys := ui.Dim("none")
		if s := machineSettings(a.p); s != nil && len(s.SSHKeys) > 0 {
			keys = strings.Join(s.SSHKeys, ", ")
			for _, k := range s.Keys() {
				if !slices.ContainsFunc(ks, func(o sshKeyState) bool { return o.rec.Name == k.Name }) {
					r.add(ui.KindWarning, a.name+" has key "+k.Name+", which vmchamp does not know",
						"vmchamp auth ssh add -m "+a.name+" --name "+k.Name+" ~/.ssh/KEY")
				}
			}
		}
		rows = append(rows, []string{a.name, stateCell(a.state), keys, sshOwnEntryText(home, a.name, a.state == "running")})
	}
	ui.Table(w, []string{"name", "state", "keys", "agent"}, rows)
	return nil
}

// askCanFunc says why questions have no buttons here; a var for tests.
var askCanFunc = func(ctx context.Context) error { return bridge.NewDesktop().AskCan(ctx) }

// machineSettings are p's settings, nil if none read.
func machineSettings(p *project.Project) *settings.Settings {
	if p == nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, err := settings.Load(path)
	if err != nil {
		return nil
	}
	return s
}

// sshOwnEntryText says whether machine name's ssh entry forwards its
// proxy already, or only from its next start.
func sshOwnEntryText(home, name string, running bool) string {
	sock, err := sshMachineSock(name)
	b, rerr := os.ReadFile(sshConfigPath(home, name))
	switch {
	case err == nil && rerr == nil && bytes.Contains(b, []byte("\n  ForwardAgent \""+strings.ReplaceAll(sock, "%", "%%")+"\"\n")):
		return ui.Green("forwarded")
	case running:
		return ui.Yellow("at its next start")
	}
	return ui.Dim("at its next start")
}

// shortFP is a fingerprint cut for a table: SHA256:Xk3fA1b2…
func shortFP(fp string) string {
	if len(fp) > 19 {
		return fp[:19] + "…"
	}
	return fp
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// sshLoadAll is vmchamp auth ssh load: every recorded key that is not
// loaded, into vmchamp's agent; ssh-add asks for passphrases.
func sshLoadAll(ctx context.Context, w io.Writer) error {
	ks, err := sshKeyStates()
	if err != nil {
		return err
	}
	if len(ks) == 0 {
		fmt.Fprintln(w, "nothing loaded · no keys yet")
		ui.Hint(w, "a key for a machine: %s", ui.Cyan("vmchamp auth ssh add -m NAME ~/.ssh/KEY"))
		return nil
	}
	n, failed := sshLoad(ctx, w, ks, func(sshKeyState) bool { return true })
	if n == 0 && failed == 0 {
		fmt.Fprintln(w, "already loaded · every key")
	}
	if failed > 0 {
		return fmt.Errorf("%d %s not loaded", failed, plural(failed, "key"))
	}
	return nil
}

// sshLoad loads the keys of ks that want says and are not loaded, each a
// line on w; how many it loaded and how many failed (warned).
func sshLoad(ctx context.Context, w io.Writer, ks []sshKeyState, want func(sshKeyState) bool) (n, failed int) {
	return sshLoadFrom(ctx, w, os.Stdin, ks, want)
}

// sshLoadFrom is sshLoad with ssh-add's stdin (nil: no terminal, ssh-add
// cannot ask for a passphrase).
func sshLoadFrom(ctx context.Context, w io.Writer, stdin io.Reader, ks []sshKeyState, want func(sshKeyState) bool) (n, failed int) {
	up, err := sshUpstream()
	if err != nil {
		ui.Warn(w, "vmchamp's ssh agent: %v", err)
		return 0, 1
	}
	var all []sshagent.Record
	for _, k := range ks {
		all = append(all, k.rec)
	}
	for _, k := range ks {
		if k.loaded || !want(k) {
			continue
		}
		if k.bad != nil {
			ui.Warn(w, "key %s not loaded: %v", k.rec.Name, k.bad)
			failed++
			continue
		}
		if err := up.Load(ctx, k.rec, all, sshKeyPathOK, stdin, os.Stderr, os.Stderr); err != nil {
			ui.Warn(w, "key %s not loaded: %v", k.rec.Name, err)
			failed++
			continue
		}
		fmt.Fprintf(w, "loaded key %s%s\n", ui.Bold(k.rec.Name), ui.Aside(shortFP(k.rec.Fingerprint)))
		n++
	}
	return n, failed
}

// sshUnload is vmchamp auth ssh unload.
func sshUnload(w io.Writer) error {
	up, err := sshUpstream()
	if err != nil {
		return err
	}
	if !up.Alive() {
		fmt.Fprintln(w, "nothing unloaded · vmchamp's agent does not run")
		return nil
	}
	if err := up.UnloadAll(); err != nil {
		return err
	}
	fmt.Fprintf(w, "unloaded every key%s\n", ui.Aside("vmchamp's agent · the next start or vmchamp auth ssh load loads them again"))
	return nil
}

// startSSHKeys loads the keys p's machine has (auth = ssh) that vmchamp's
// agent lacks, before anything else of the start: ssh-add asks for
// passphrases on the terminal. A key that does not load stops the start
// (without a terminal: one with a passphrase), naming vmchamp auth ssh
// load. A key no record has is a warning: the machine works without it.
func startSSHKeys(ctx context.Context, w io.Writer, s *settings.Settings) error {
	if !s.AuthSSH() || len(s.SSHKeys) == 0 {
		return nil
	}
	ks, err := sshKeyStates()
	if err != nil {
		return fmt.Errorf("auth ssh: %w", err)
	}
	var want []string
	for _, k := range s.Keys() {
		want = append(want, k.Name)
		if !slices.ContainsFunc(ks, func(o sshKeyState) bool { return o.rec.Name == k.Name }) {
			ui.Warn(w, "auth ssh: key %s is not known to vmchamp: %s", k.Name, ui.Cyan("vmchamp auth ssh add --name "+k.Name+" ~/.ssh/KEY"))
		}
	}
	mine := func(k sshKeyState) bool { return slices.Contains(want, k.rec.Name) }
	if !slices.ContainsFunc(ks, func(k sshKeyState) bool { return !k.loaded && mine(k) }) {
		return nil
	}
	var stdin io.Reader = os.Stdin
	terminal := ui.Interactive()
	if !terminal {
		stdin = nil
	}
	if _, failed := sshLoadFrom(ctx, w, stdin, ks, mine); failed > 0 {
		why := ""
		if !terminal {
			why = " (no terminal to ask for a passphrase)"
		}
		return fmt.Errorf("auth ssh: %d %s of the machine not loaded%s: %s, then start again", failed, plural(failed, "key"), why, ui.Cyan("vmchamp auth ssh load"))
	}
	return nil
}
