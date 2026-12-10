package main

// vmchamp secret: the secrets a machine may ask for with vmchamp-secret
// (package secret: host files, the keyring, rbw, commands), and the
// questions open (package bridge's host socket). Answering is
// interactive only: the desktop notice, or the picker of vmchamp secret
// pending at a terminal. No command answers by ID, so no script on the
// host says yes by accident.

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/secret"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

var secretCommands = []string{"add", "rm", "pending"}

var secretSubDescs = map[string]string{
	"add":     "list a secret the machine may ask for",
	"rm":      "take a name off the list",
	"pending": "answer the machines' open requests",
}

func secretFlags() (*flag.FlagSet, *string, *bool, *string) {
	fl := newFlags("secret")
	comment := fl.String("comment", "", "add: a `TEXT` the machine sees with the name")
	cmd := fl.Bool("cmd", false, "add: the words after -- are a command that prints the secret")
	return fl, comment, cmd, machineFlag(fl)
}

// secretCmd is vmchamp secret, add NAME SOURCE, add NAME --cmd -- PROGRAM
// ARG…, rm NAME (each with -m), and pending.
func secretCmd(ctx context.Context, args []string) error {
	fl, comment, isCmd, machine := secretFlags()
	pos := parseInterspersed(fl, args)
	sub := ""
	if len(pos) > 0 && slices.Contains(secretCommands, pos[0]) {
		sub, pos = pos[0], pos[1:]
	}
	if sub != "add" && *comment != "" {
		commandError(fl.Name(), "--comment is add's: vmchamp secret add NAME SOURCE --comment TEXT")
	}
	if sub != "add" && *isCmd {
		commandError(fl.Name(), "--cmd is add's: vmchamp secret add NAME --cmd -- PROGRAM ARG…")
	}
	// One argument more than the subcommand takes: the machine, given the
	// old way.
	if n := map[string]int{"": 1, "add": 3, "rm": 2}[sub]; n > 0 && len(pos) == n && !*isCmd {
		oldMachineArg(ctx, strings.TrimSpace("secret "+sub), pos[0], pos[1:])
	}
	switch sub {
	case "":
		if len(pos) > 0 {
			commandError(fl.Name(), "unknown %q: one of %s, or none to list the secrets", pos[0], strings.Join(secretCommands, ", "))
		}
		p, err := target(ctx, *machine)
		if err != nil {
			return err
		}
		return secretOverview(os.Stdout, p)
	case "pending":
		if len(pos) > 0 || *machine != "" {
			commandError(fl.Name(), "secret pending takes no arguments: it shows the requests of all machines")
		}
		return secretPending(ctx, os.Stdout)
	case "add":
		switch {
		case *isCmd && len(pos) < 2:
			commandError(fl.Name(), "secret add --cmd takes NAME and the command after --: vmchamp secret add db --cmd -- ~/bin/get-db-pass")
		case !*isCmd && len(pos) != 2:
			commandError(fl.Name(), "secret add takes NAME SOURCE: vmchamp secret add gh-token ~/.config/gh/token")
		}
	case "rm":
		if len(pos) != 1 {
			commandError(fl.Name(), "secret rm takes NAME")
		}
	}
	p, err := target(ctx, *machine)
	if err != nil {
		return err
	}
	engine.SetLockOwner("secret " + p.Name)
	if sub == "add" {
		e, err := secretEntry(pos[0], pos[1:], *isCmd, *comment)
		if err != nil {
			return err
		}
		return secretAdd(os.Stdout, p, e)
	}
	return secretRm(os.Stdout, p, pos[0])
}

// secretEntry is the entry add makes of NAME and its source: a path, a
// reference (keyring:…, rbw:…), or with cmd the command's words. A
// relative path, or a program given by name, becomes absolute here (a
// program through the PATH of this shell); a path in the home is kept
// under ~.
func secretEntry(name string, src []string, cmd bool, comment string) (secret.Entry, error) {
	e := secret.Entry{Name: name, Comment: comment}
	if !secret.ValidName(name) {
		return e, fmt.Errorf("%q: %s", name, secret.NameRule)
	}
	h := homeDir()
	abs := func(p string, program bool) (string, error) {
		if strings.HasPrefix(p, "~") && p != "~" && !strings.HasPrefix(p, "~/") {
			return "", fmt.Errorf("%s: only ~ and ~/… are expanded", p)
		}
		if !strings.HasPrefix(p, "~") && !filepath.IsAbs(p) {
			if program && !strings.Contains(p, "/") {
				lp, err := exec.LookPath(p)
				if err != nil {
					return "", fmt.Errorf("%s: no such program in PATH; give its path", p)
				}
				p = lp
			}
			a, err := filepath.Abs(p)
			if err != nil {
				return "", err
			}
			p = a
		}
		if h != "" && filepath.IsAbs(p) {
			p = tildeHome(filepath.Clean(p), h)
		}
		return p, nil
	}
	switch s := src[0]; {
	case cmd:
		prog, err := abs(s, true)
		if err != nil {
			return e, err
		}
		e.Cmd = append([]string{prog}, src[1:]...)
	case strings.HasPrefix(s, secret.PrefixKeyring), strings.HasPrefix(s, secret.PrefixRbw):
		e.From = s
	default:
		p, err := abs(s, false)
		if err != nil {
			return e, err
		}
		e.Path = p
	}
	return e, e.Check()
}

// hostSecretRules are the rules a listed secret is read under: the dirs
// a machine can write are every project's dir (the settings say which),
// the homes kept for machines, vmchamp's own dirs; dirs, if given, too.
// The keyring is on the desktop's session bus.
func hostSecretRules(dirs ...string) secret.Rules {
	r := secret.Rules{Home: homeDir(), UID: os.Getuid(), Bus: bridge.NewDesktop().BusAddress}
	for _, f := range []func() (string, error){project.HomesDir, project.ConfigDir, project.CacheDir, project.DataDir} {
		if d, err := f(); err == nil {
			r.Forbidden = append(r.Forbidden, d)
		}
	}
	for _, n := range savedNames() {
		if filepath.IsAbs(n.owner) {
			r.Forbidden = append(r.Forbidden, n.owner)
		}
	}
	for _, d := range dirs {
		if d != "" {
			r.Forbidden = append(r.Forbidden, d)
		}
	}
	return r
}

// bridgeSecretRules are hostSecretRules for p's bridge: the keyring on
// desk's bus, and a command learns the machine and the project.
func bridgeSecretRules(p *project.Project, desk *bridge.Desktop) secret.Rules {
	r := hostSecretRules(p.Dir)
	r.Bus = desk.BusAddress
	r.Extra = []string{"VMCHAMP_PROJECT=" + p.Name, "VMCHAMP_PROJECT_DIR=" + p.Dir}
	return r
}

// loadSecrets is p's list.
func loadSecrets(p *project.Project) (string, []secret.Entry, error) {
	path, err := p.SecretsFile()
	if err != nil {
		return "", nil, err
	}
	es, err := secret.Load(path)
	return path, es, err
}

// secretAdd lists e for p, or replaces the entry of its name. Its source
// is checked now: what the rules refuse is an error; a file not there
// yet, or a keyring or rbw that does not answer now, only a warning.
func secretAdd(w io.Writer, p *project.Project, e secret.Entry) error {
	if err := e.Check(); err != nil {
		return err
	}
	name := e.Name
	file, es, err := loadSecrets(p)
	if err != nil {
		return err
	}
	_, err = hostSecretRules(p.Dir).Check(e)
	switch {
	case err == nil:
	case e.Kind() == secret.KindFile && errors.Is(err, fs.ErrNotExist):
		ui.Warn(w, "%s does not exist yet: a request for %s fails until it does", e.Path, name)
	case e.Kind() == secret.KindKeyring || e.Kind() == secret.KindRbw && errors.Is(err, secret.ErrNotInstalled):
		ui.Warn(w, "%v: a request for %s fails until that changes", err, name)
	default:
		return err
	}
	old, had := secret.Find(es, name)
	if !had && len(es) >= secret.MaxEntries {
		return fmt.Errorf("%s lists %d secrets already, the most it may", p.Name, secret.MaxEntries)
	}
	es = slices.DeleteFunc(es, func(x secret.Entry) bool { return x.Name == name })
	es = append(es, e)
	if err := secret.Save(file, es); err != nil {
		return err
	}
	secretForget(p, name)
	verb := "added"
	if had {
		verb = "replaced"
		if reflect.DeepEqual(old, e) {
			verb = "has"
		}
	}
	fmt.Fprintf(w, "%s  %s %s %s %s\n", ui.Bold(p.Name), verb, name, ui.Dim("·"), e.Source())
	switch n := projectNetwork(p); n {
	case engine.NetAll, engine.NetInternet:
		ui.Warn(w, "%s has network %s: once read, the content can leave the machine to anywhere · %s limits where it can go", p.Name, n, ui.Cyan("vmchamp network filtered"))
	}
	fmt.Fprintf(w, "in the machine: %s %s the machine sees the name and comment, never where it comes from\n", ui.Cyan("vmchamp-secret "+name), ui.Dim("·"))
	return nil
}

// secretRm takes name off p's list; its grants end at once.
func secretRm(w io.Writer, p *project.Project, name string) error {
	file, es, err := loadSecrets(p)
	if err != nil {
		return err
	}
	if _, ok := secret.Find(es, name); !ok {
		return fmt.Errorf("%s has no secret %s: %s lists them", p.Name, name, ui.Cyan("vmchamp secret"))
	}
	es = slices.DeleteFunc(es, func(x secret.Entry) bool { return x.Name == name })
	if err := secret.Save(file, es); err != nil {
		return err
	}
	secretForget(p, name)
	fmt.Fprintf(w, "%s  removed %s\n", ui.Bold(p.Name), name)
	return nil
}

// secretForget tells p's bridge, if it runs, that name changed: its
// grants end. Best effort: without a bridge there are none.
func secretForget(p *project.Project, name string) {
	if sock, err := p.BridgeSocketFile(); err == nil {
		bridge.SockCall(sock, bridge.SockRequest{Op: "forget", Name: name})
	}
}

// bridgeSecrets is what p's bridge says of its secrets; ok false without
// a bridge that answers.
func bridgeSecrets(p *project.Project) (bridge.SecretState, bool) {
	sock, err := p.BridgeSocketFile()
	if err != nil {
		return bridge.SecretState{}, false
	}
	a, err := bridge.SockCall(sock, bridge.SockRequest{Op: "state"})
	if err != nil || a.State == nil {
		return bridge.SecretState{}, false
	}
	return *a.State, true
}

// grantNote is a grant for the overview: "allowed 7 min more".
func grantNote(g bridge.Grant, now time.Time) string {
	if g.Stop {
		return "allowed until the machine stops"
	}
	left := g.Until.Sub(now)
	if left < time.Minute {
		return fmt.Sprintf("allowed %d s more", int(left.Seconds()))
	}
	return fmt.Sprintf("allowed %d min more", int((left + time.Minute - 1).Minutes()))
}

// secretOverview lists p's secrets with their grants, and how many
// questions of its machine are open.
func secretOverview(w io.Writer, p *project.Project) error {
	_, es, err := loadSecrets(p)
	if err != nil {
		return err
	}
	st, _ := bridgeSecrets(p)
	writeSecretOverview(w, p, es, st, time.Now())
	return nil
}

func writeSecretOverview(w io.Writer, p *project.Project, es []secret.Entry, st bridge.SecretState, now time.Time) {
	if len(es) == 0 {
		fmt.Fprintf(w, "%s has no secrets %s %s\n", p.Name, ui.Dim("·"), ui.Cyan("vmchamp secret add NAME PATH"))
	} else {
		head := "secrets of " + p.Name
		if p.Dir != "" {
			head += " (" + tildeHome(p.Dir, homeDir()) + ")"
		}
		fmt.Fprintln(w, ui.Bold(head))
		var rows [][]string
		for _, e := range es {
			note := ""
			if i := slices.IndexFunc(st.Grants, func(g bridge.Grant) bool { return g.Name == e.Name }); i >= 0 {
				note = ui.Yellow(grantNote(st.Grants[i], now))
			}
			rows = append(rows, []string{e.Name, e.Source(), e.Comment, note})
		}
		writeColumns(w, rows)
	}
	switch n := len(st.Pending); n {
	case 0:
	case 1:
		fmt.Fprintf(w, "1 request pending: %s\n", ui.Cyan("vmchamp secret pending"))
	default:
		fmt.Fprintf(w, "%d requests pending: %s\n", n, ui.Cyan("vmchamp secret pending"))
	}
}

// writeColumns writes rows indented 2, two spaces between columns,
// empty cells at the end left out.
func writeColumns(w io.Writer, rows [][]string) {
	var widths []int
	for _, r := range rows {
		for i, c := range r {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], ui.Visible(c))
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-ui.Visible(c)+2))
			}
		}
		fmt.Fprintln(w, "  "+strings.TrimRight(b.String(), " "))
	}
}

// pendingQ is an open question with the socket of the bridge that asks.
type pendingQ struct {
	bridge.Question
	sock string
}

// allPending are the questions of every bridge that answers, newest
// first.
func allPending() []pendingQ {
	dir, err := project.ProjectsCacheDir()
	if err != nil {
		return nil
	}
	socks, _ := filepath.Glob(filepath.Join(dir, "*"+project.BridgeSocketExt))
	var qs []pendingQ
	for _, s := range socks {
		a, err := bridge.SockCall(s, bridge.SockRequest{Op: "state"})
		if err != nil || a.State == nil {
			continue
		}
		for _, q := range a.State.Pending {
			qs = append(qs, pendingQ{q, s})
		}
	}
	slices.SortStableFunc(qs, func(a, b pendingQ) int { return b.Asked.Compare(a.Asked) })
	return qs
}

// secretPending shows the open questions: at a terminal a picker to
// answer them, else a plain list that says where to answer. The one
// place where a terminal changes what a command does (the guide says
// so): answers come from the user alone, never from a script.
func secretPending(ctx context.Context, w io.Writer) error {
	if !tuiTerminal() {
		writePendingList(w, allPending(), time.Now())
		return nil
	}
	pk := pendingPicker(allPending, func(q pendingQ, c bridge.Choice) error {
		a, err := bridge.SockCall(q.sock, bridge.SockRequest{Op: "answer", ID: q.ID, Name: q.Name, Choice: c})
		if err == nil && a.Error != "" {
			err = errors.New(a.Error)
		}
		return err
	}, time.Now)
	err := pk.Run(ctx, stdin, w)
	if errors.Is(err, context.Canceled) {
		return ui.ErrCancelled
	}
	return err
}

// writePendingList is the list without a terminal.
func writePendingList(w io.Writer, qs []pendingQ, now time.Time) {
	if len(qs) == 0 {
		fmt.Fprintln(w, "no pending requests")
		return
	}
	var rows [][]string
	for _, q := range qs {
		rows = append(rows, []string{q.ID, q.Asked.Format(time.TimeOnly), q.Machine, q.Name, q.Comment})
	}
	ui.Table(w, []string{"ID", "ASKED", "MACHINE", "NAME", "COMMENT"}, rows)
	fmt.Fprintf(w, "answer in the desktop notice, or run %s at a terminal\n", ui.Cyan("vmchamp secret pending"))
}

// pickKeys are the picker's answers.
var pickKeys = map[string]bridge.Choice{"o": bridge.ChoiceOnce, "t": bridge.Choice10m, "s": bridge.ChoiceStop, "n": bridge.ChoiceDeny}

// pendingPicker is the picker of the questions list gives; answer
// answers one.
func pendingPicker(list func() []pendingQ, answer func(pendingQ, bridge.Choice) error, now func() time.Time) *ui.Picker {
	var qs []pendingQ
	home := homeDir()
	return &ui.Picker{
		Title: "pending secret requests · newest first",
		Empty: "no pending requests",
		Hints: []string{"↑↓ choose · o once · t 10 min · s until stop · n deny · Esc back", "o once · t 10 min · s stop · n deny · Esc back", "o t s n · Esc"},
		Rows: func() []ui.PickRow {
			qs = list()
			var rows []ui.PickRow
			t := now()
			for _, q := range qs {
				rows = append(rows, ui.PickRow{Key: q.sock + " " + q.ID + " " + q.Name,
					Cells: []string{q.Asked.Format(time.TimeOnly), q.Machine, q.Name, q.Comment, cmp.Or(tildeHome(q.Path, home), q.From)},
					Help:  pendingHelp(q.Question, t)})
			}
			return rows
		},
		Act: func(r ui.PickRow, k string) (string, error) {
			c, ok := pickKeys[k]
			if !ok {
				return "", nil
			}
			i := slices.IndexFunc(qs, func(q pendingQ) bool { return q.sock+" "+q.ID+" "+q.Name == r.Key })
			if i < 0 {
				return "", bridge.ErrAnswered
			}
			q := qs[i]
			if err := answer(q, c); err != nil {
				return "", err
			}
			switch c {
			case bridge.ChoiceDeny:
				return fmt.Sprintf("denied %s to %s", q.Name, q.Machine), nil
			case bridge.Choice10m:
				return fmt.Sprintf("allowed %s to %s for 10 min", q.Name, q.Machine), nil
			case bridge.ChoiceStop:
				return fmt.Sprintf("allowed %s to %s until it stops", q.Name, q.Machine), nil
			}
			return fmt.Sprintf("allowed %s to %s once", q.Name, q.Machine), nil
		},
	}
}

// pendingHelp is the line of the chosen question: "app (network
// filtered) wants gh-token: asked 12 s ago, waits 108 s more".
func pendingHelp(q bridge.Question, now time.Time) string {
	who := q.Machine
	if q.Network != "" {
		who += " (network " + q.Network + ")"
	}
	s := fmt.Sprintf("%s wants %s: asked %s ago, waits %s more", who, q.Name, secs(now.Sub(q.Asked)), secs(q.Deadline.Sub(now)))
	if q.Claim != "" {
		s += fmt.Sprintf("; the machine says %q asks", q.Claim)
	}
	return s
}

// secs is d as "12 s", at least 0.
func secs(d time.Duration) string {
	return fmt.Sprintf("%d s", max(int(d.Round(time.Second).Seconds()), 0))
}

// secretKinds are the references add takes besides a path, for
// completion.
var secretKinds = []cand{
	{secret.PrefixKeyring, "an item of the desktop's keyring: keyring:ATTR=VALUE,…"},
	{secret.PrefixRbw, "an entry of rbw (Bitwarden): rbw:NAME or rbw:NAME#FIELD"},
}

// secretComplete completes the words after vmchamp secret: subcommands,
// then add's NAME (none offered) and SOURCE (files, by the shell; or the
// start of a reference: keyring:, rbw:), with --cmd the program after --
// (files), rm's NAME (the project's), --comment, --cmd, -m.
func secretComplete(ctx context.Context, w io.Writer, words []string) {
	words, machine, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	var pos []string
	isCmd, dashes := false, false
	for i := 0; i < len(prev); i++ {
		switch a := prev[i]; {
		case dashes:
			pos = append(pos, a)
		case a == "--":
			dashes = true
		case a == "--comment":
			i++
		case a == "--cmd":
			isCmd = true
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	if !dashes && len(prev) > 0 && prev[len(prev)-1] == "--comment" {
		return // free text
	}
	sub := ""
	if len(pos) > 0 && slices.Contains(secretCommands, pos[0]) {
		sub, pos = pos[0], pos[1:]
	}
	if sub == "add" && isCmd {
		// NAME --cmd -- PROGRAM ARG…: the program is a file; its
		// arguments are its own.
		if dashes && len(pos) == 1 {
			cs = pathCands(compFiles)
		} else if !dashes && len(pos) == 1 && strings.HasPrefix(cur, "-") {
			cs = append(cs, cand{"--", "the command follows"})
		}
		return
	}
	if strings.HasPrefix(cur, "-") && !dashes {
		if sub == "add" {
			cs = append(cs, cand{"--comment", "say what it is; the machine sees it with the name"},
				cand{"--cmd", "the words after -- are a command that prints it"})
		}
		if sub != "pending" {
			cs = append(cs, machineOptCand)
		}
		cs = append(cs, cand{"--help", "show help"})
		return
	}
	switch sub {
	case "":
		if len(pos) == 0 {
			for _, s := range secretCommands {
				cs = append(cs, cand{s, secretSubDescs[s]})
			}
		}
	case "add":
		// NAME SOURCE: after a word, a path, or the start of a reference
		// once the word starts like one ("k", "rb"): the shell completes
		// files or words, not both at once.
		if len(pos) != 1 {
			return
		}
		for _, k := range secretKinds {
			if cur != "" && strings.HasPrefix(k.word, cur) && cur != k.word {
				cs = append(cs, k)
			}
		}
		if len(cs) == 0 && !strings.HasPrefix(cur, secret.PrefixKeyring) && !strings.HasPrefix(cur, secret.PrefixRbw) {
			cs = pathCands(compFiles)
		}
	case "rm":
		if len(pos) > 0 {
			return
		}
		p, err := findTarget(ctx, machine)
		if err != nil {
			return
		}
		_, es, _ := loadSecrets(p)
		for _, e := range es {
			cs = append(cs, cand{e.Name, e.Comment})
		}
	}
}
