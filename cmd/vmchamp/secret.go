package main

// vmchamp secret: the host files a machine may ask to read with
// vmchamp-secret (package secret), and the questions open (package
// bridge's host socket). Answering is interactive only: the desktop
// notice, or the picker of vmchamp secret pending at a terminal. No
// command answers by ID, so no script on the host says yes by accident.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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
	"add":     "list a host file the machine may ask to read",
	"rm":      "take a name off the list",
	"pending": "answer the machines' open requests",
}

func secretFlags() (*flag.FlagSet, *string) {
	fl := newFlags("secret")
	comment := fl.String("comment", "", "add: a `TEXT` the machine sees with the name")
	return fl, comment
}

// secretCmd is vmchamp secret [NAME | DIR], add [NAME | DIR] NAME PATH,
// rm [NAME | DIR] NAME, pending.
func secretCmd(ctx context.Context, args []string) error {
	fl, comment := secretFlags()
	pos := parseInterspersed(fl, args)
	sub := ""
	if len(pos) > 0 && slices.Contains(secretCommands, pos[0]) {
		sub, pos = pos[0], pos[1:]
	}
	if sub != "add" && *comment != "" {
		commandError(fl.Name(), "--comment is add's: vmchamp secret add NAME PATH --comment TEXT")
	}
	switch sub {
	case "":
		if len(pos) > 1 {
			commandError(fl.Name(), "unknown %q: one of %s, or a machine to list its secrets", pos[0], strings.Join(secretCommands, ", "))
		}
		p, err := target(ctx, strings.Join(pos, ""))
		if err != nil {
			return err
		}
		return secretOverview(os.Stdout, p)
	case "pending":
		if len(pos) > 0 {
			commandError(fl.Name(), "secret pending takes no arguments: it shows the requests of all machines")
		}
		return secretPending(ctx, os.Stdout)
	case "add":
		if len(pos) < 2 || len(pos) > 3 {
			commandError(fl.Name(), "secret add takes NAME PATH, a machine first if not this directory's: vmchamp secret add gh-token ~/.config/gh/token")
		}
	case "rm":
		if len(pos) < 1 || len(pos) > 2 {
			commandError(fl.Name(), "secret rm takes NAME, a machine first if not this directory's")
		}
	}
	tgt := ""
	if n := map[string]int{"add": 3, "rm": 2}[sub]; len(pos) == n {
		tgt, pos = pos[0], pos[1:]
	}
	p, err := target(ctx, tgt)
	if err != nil {
		return err
	}
	engine.SetLockOwner("secret " + p.Name)
	if sub == "add" {
		return secretAdd(os.Stdout, p, pos[0], pos[1], *comment)
	}
	return secretRm(os.Stdout, p, pos[0])
}

// hostSecretRules are the rules a listed file is read under: the dirs a
// machine can write are every project's dir (the settings say which),
// the homes kept for machines, vmchamp's own dirs; dirs, if given, too.
func hostSecretRules(dirs ...string) secret.Rules {
	r := secret.Rules{Home: homeDir(), UID: os.Getuid()}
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

// loadSecrets is p's list.
func loadSecrets(p *project.Project) (string, []secret.Entry, error) {
	path, err := p.SecretsFile()
	if err != nil {
		return "", nil, err
	}
	es, err := secret.Load(path)
	return path, es, err
}

// secretAdd lists path as name for p, or replaces the entry.
func secretAdd(w io.Writer, p *project.Project, name, path, comment string) error {
	if !secret.ValidName(name) {
		return fmt.Errorf("%q: %s", name, secret.NameRule)
	}
	if strings.HasPrefix(path, "~") && path != "~" && !strings.HasPrefix(path, "~/") {
		return fmt.Errorf("%s: only ~ and ~/… are expanded", path)
	}
	if !strings.HasPrefix(path, "~") && !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		path = abs
	}
	if h := homeDir(); h != "" && filepath.IsAbs(path) {
		path = tildeHome(filepath.Clean(path), h)
	}
	e := secret.Entry{Name: name, Path: path, Comment: comment}
	if err := e.Check(); err != nil {
		return err
	}
	file, es, err := loadSecrets(p)
	if err != nil {
		return err
	}
	if _, err := hostSecretRules(p.Dir).Check(e); errors.Is(err, fs.ErrNotExist) {
		ui.Warn(w, "%s does not exist yet: a request for %s fails until it does", path, name)
	} else if err != nil {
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
		if old == e {
			verb = "has"
		}
	}
	fmt.Fprintf(w, "%s  %s %s %s %s\n", ui.Bold(p.Name), verb, name, ui.Dim("·"), path)
	switch n := projectNetwork(p); n {
	case engine.NetAll, engine.NetInternet:
		ui.Warn(w, "%s has network %s: once read, the content can leave the machine to anywhere · %s limits where it can go", p.Name, n, ui.Cyan("vmchamp network filtered"))
	}
	fmt.Fprintf(w, "in the machine: %s %s the machine sees the name and comment, never the path\n", ui.Cyan("vmchamp-secret "+name), ui.Dim("·"))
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
			rows = append(rows, []string{e.Name, e.Path, e.Comment, note})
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
					Cells: []string{q.Asked.Format(time.TimeOnly), q.Machine, q.Name, q.Comment, tildeHome(q.Path, home)},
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

// secretComplete completes the words after vmchamp secret: subcommands
// or a machine, then add's NAME (none offered) and PATH (files), rm's
// NAME (the project's), --comment.
func secretComplete(ctx context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	var pos []string
	for i := 0; i < len(prev); i++ {
		switch a := prev[i]; {
		case a == "--comment":
			i++
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	if len(prev) > 0 && prev[len(prev)-1] == "--comment" {
		return // free text
	}
	sub := ""
	if len(pos) > 0 && slices.Contains(secretCommands, pos[0]) {
		sub, pos = pos[0], pos[1:]
	}
	if strings.HasPrefix(cur, "-") {
		if sub == "add" {
			cs = append(cs, cand{"--comment", "say what it is; the machine sees it with the name"})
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
			cs = append(cs, machineCands(ctx, false)...)
		}
	case "add":
		// [machine] NAME PATH: after a word, the PATH.
		if len(pos) == 1 || len(pos) == 2 {
			cs = fileCands(cur)
		}
		if len(pos) == 0 {
			for _, c := range machineCands(ctx, false) {
				cs = append(cs, cand{c.word, "machine: " + c.desc})
			}
		}
	case "rm":
		if len(pos) > 1 {
			return
		}
		tgt := ""
		if len(pos) == 1 {
			tgt = pos[0]
		}
		p, err := findTarget(ctx, tgt)
		if err != nil {
			return
		}
		_, es, _ := loadSecrets(p)
		for _, e := range es {
			cs = append(cs, cand{e.Name, e.Comment})
		}
		if len(pos) == 0 {
			for _, c := range machineCands(ctx, false) {
				cs = append(cs, cand{c.word, "machine: " + c.desc})
			}
		}
	}
}

// fileCands completes cur (~ allowed) to files and directories, the
// latter ending in /.
func fileCands(cur string) []cand {
	home := homeDir()
	pat := cur
	if rest, ok := strings.CutPrefix(cur, "~"); ok && home != "" {
		pat = home + rest
	}
	ms, _ := filepath.Glob(globEscape(pat) + "*")
	hidden := strings.HasPrefix(filepath.Base(pat+"x"), ".")
	var cs []cand
	for _, m := range ms {
		fi, err := os.Stat(m)
		if err != nil || !hidden && strings.HasPrefix(filepath.Base(m), ".") {
			continue
		}
		if pat != cur {
			m = "~" + strings.TrimPrefix(m, home)
		}
		if fi.IsDir() {
			m += "/"
		}
		cs = append(cs, cand{m, ""})
	}
	return cs
}
