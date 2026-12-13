package main

// askrule: an agent in the machine asks for a network rule
// (vmchamp-info filter ask); the bridge checks it and records it (package
// asks), the user decides in vmchamp filter. The machine is not trusted:
// it gets only narrow rules asked (egress.Rule.Wide), at most
// asks.MaxOpen open at once, a denied one not again for asks.DeniedFor,
// and never changes a rule.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// netAskView answers a net ask: the ask as recorded, or refused and
// why. No notice goes to the user (too many notices, user 2026-12-11):
// the agent tells them in its reply; status and ls show the open asks.
func netAskView(_ context.Context, p *project.Project, req bridge.Request, now time.Time) (*guest.NetAsk, error) {
	refuse := func(rule, why string) (*guest.NetAsk, error) {
		return &guest.NetAsk{Rule: rule, State: guest.AskRefused, Reason: why}, nil
	}
	if mode := projectNetwork(p); mode != engine.NetFiltered {
		return refuse(req.Rule, fmt.Sprintf("the network mode is %s; rules count only in mode filtered", mode))
	}
	_, _, rs, _, err := projectRules(p)
	if err != nil {
		return nil, err
	}
	r, err := rs.ParseLine(req.Rule)
	if err != nil {
		return refuse(req.Rule, err.Error())
	}
	if w := r.Wide(); w != "" {
		return refuse(r.Text, w)
	}
	for _, x := range rs.List() {
		if x.Key() == r.Key() {
			return &guest.NetAsk{Rule: r.Text, State: guest.AskAllowed, Reason: x.Label()}, nil
		}
	}
	why := bridge.AskWhy(req.Text)
	if why == "" {
		return refuse(r.Text, "--why is empty once control and invisible characters are taken out")
	}
	path, err := p.AskFile()
	if err != nil {
		return nil, err
	}
	var a asks.Ask
	var isNew bool
	err = asks.Update(path, func(f *asks.File) error {
		a, isNew, err = f.Add(r.Text, r.Key(), why, now)
		return err
	})
	var de *asks.DeniedError
	switch {
	case errors.Is(err, asks.ErrFull):
		return refuse(r.Text, fmt.Sprintf("%d asks are open, the most there may be; the user decides them first (vmchamp-info filter ask --status)", asks.MaxOpen))
	case errors.As(err, &de):
		v, _ := refuse(r.Text, "the user denied it lately")
		v.Retry = de.Until
		return v, nil
	case err != nil:
		return nil, err
	}
	v := netAsk(a)
	v.New = isNew
	return v, nil
}

// netAsk is a as the machine sees it.
func netAsk(a asks.Ask) *guest.NetAsk {
	v := &guest.NetAsk{Rule: a.Rule, State: a.State, Why: a.Why, Asked: a.Asked, Decided: a.Decided, UntilStop: a.UntilStop}
	if a.State == asks.Denied {
		v.Retry = a.Decided.Add(asks.DeniedFor)
	}
	return v
}

// netAskedView answers a net asked: the asks of lately.
func netAskedView(p *project.Project) (*guest.NetAsks, error) {
	path, err := p.AskFile()
	if err != nil {
		return nil, err
	}
	f, err := asks.Read(path)
	if err != nil {
		return nil, err
	}
	v := &guest.NetAsks{Network: projectNetwork(p), Asks: []guest.NetAsk{}}
	for _, a := range f.Asks {
		v.Asks = append(v.Asks, *netAsk(a))
	}
	return v, nil
}

// asksOpen says n open asks: "1 ask open", "3 asks open".
func asksOpen(n int) string {
	if n == 1 {
		return "1 ask open"
	}
	return fmt.Sprintf("%d asks open", n)
}

// askItem is status's line of the open asks as (at least one); target is
// the -m that names the machine, if any.
func askItem(as []asks.Ask, target string) check.Item {
	d := "the machine asks for a rule: " + as[0].Rule
	if len(as) > 1 {
		rules := make([]string, len(as))
		for i, a := range as {
			rules[i] = a.Rule
		}
		d = asksOpen(len(as)) + ": " + strings.Join(rules, ", ")
	}
	return check.Item{Status: check.Warn, Label: "ask", Detail: d, Hint: "vmchamp filter" + target + " · decide there"}
}

// lsAsks writes ls's lines of the machines' open asks.
func lsAsks(w io.Writer, ms []engine.Machine) {
	for _, m := range ms {
		p := project.Scratch(project.NameOf(m.Name))
		if d := m.Labels[engine.ProjectLabel]; d != "" {
			if project.NotOurs(d) {
				continue
			}
			p = project.At(d)
			p.Name = project.NameOf(m.Name)
		}
		switch as := openAsks(p); len(as) {
		case 0:
		case 1:
			ui.Problem(w, ui.KindNote, p.Name+" asks for a network rule: "+as[0].Rule, "vmchamp filter -m "+p.Name+" · decide there")
		default:
			ui.Problem(w, ui.KindNote, p.Name+": "+asksOpen(len(as))+" for network rules", "vmchamp filter -m "+p.Name+" · decide there")
		}
	}
}

// askLockFile is the lock of p's AskFile (asks.Update), for rm.
func askLockFile(p *project.Project) func() (string, error) {
	return func() (string, error) {
		path, err := p.AskFile()
		return path + ".lock", err
	}
}

// endAsks is what a stop of p's machine ends of its asks: the rules
// allowed until it stops go from the rules file, the open asks go (their
// agent is gone). The rules taken out, for the caller to say.
func endAsks(p *project.Project) ([]string, error) {
	path, b, err := readRulesFile(p)
	if err != nil {
		return nil, err
	}
	nb, gone := asks.StripUntilStop(b)
	if gone != nil {
		if err := writeRules(path, nb); err != nil {
			return nil, err
		}
	}
	if apath, err := p.AskFile(); err == nil {
		if _, err := os.Stat(apath); err == nil {
			err = asks.Update(apath, func(f *asks.File) error {
				if !f.Drop() {
					return errNoChange
				}
				return nil
			})
			if err != nil && !errors.Is(err, errNoChange) {
				return gone, err
			}
		}
	}
	return gone, nil
}

var errNoChange = errors.New("no change")

// sayEndAsks tells what endAsks took out, on w.
func sayEndAsks(w io.Writer, p *project.Project) {
	gone, err := endAsks(p)
	if err != nil {
		ui.Warn(w, "rules allowed until stop: %v", err)
		return
	}
	for _, l := range gone {
		fmt.Fprintf(w, "rule allowed until stop taken out: %s\n", ui.Safe(l))
	}
}

// openAsks are p's open asks, oldest first; none if unreadable.
func openAsks(p *project.Project) []asks.Ask {
	path, err := p.AskFile()
	if err != nil {
		return nil
	}
	f, err := asks.Read(path)
	if err != nil {
		return nil
	}
	return f.Opens()
}
