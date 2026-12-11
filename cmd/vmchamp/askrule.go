package main

// askrule: an agent in the machine asks for a network rule
// (vmchamp-info filter ask); the bridge checks it and records it (package
// asks), the user decides in vmchamp filter. The machine is not trusted:
// it gets only narrow rules asked (egress.Rule.Wide), one at a time, a
// denied one not again for asks.DeniedFor, and never changes a rule.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// askNotice tells the user of a new ask: the way it went (bridge's
// Notice...). Nil: nobody to tell.
type askNotice func(title, body string) (way, why string)

// netAskView answers a net ask: the ask as recorded, or refused and
// why. notice tells the user of a new one (setting notify decides).
func netAskView(_ context.Context, p *project.Project, req bridge.Request, notice askNotice, now time.Time) (*guest.NetAsk, error) {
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
		if x.Text == r.Text {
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
		a, isNew, err = f.Add(r.Text, why, now)
		return err
	})
	var de *asks.DeniedError
	switch {
	case errors.Is(err, asks.ErrBusy):
		f, _ := asks.Read(path)
		open := ""
		if o := f.Open(); o != nil {
			open = ": " + o.Rule
		}
		return refuse(r.Text, "another ask is open"+open+"; the user decides it first")
	case errors.As(err, &de):
		v, _ := refuse(r.Text, "the user denied it lately")
		v.Retry = de.Until
		return v, nil
	case err != nil:
		return nil, err
	}
	v := netAsk(a)
	v.New = isNew
	if isNew {
		v.Notice = tellAsk(p, r, notice)
	}
	return v, nil
}

// tellAsk tells the user of the new ask of rule r, the way bridge's
// notify goes (setting notify decides); the way it went.
func tellAsk(p *project.Project, r egress.Rule, notice askNotice) string {
	if on, err := projectNotify(p); err != nil || !on {
		return bridge.NoticeOff
	}
	if notice == nil {
		return bridge.NoticeNone
	}
	way, _ := notice(bridge.NoticeTitle(p.Name, ""), askNoticeText(p.Name, r.Text))
	return way
}

// askNoticeText is the notice of an ask of rule by machine name.
func askNoticeText(name, rule string) string {
	return bridge.NoticeText(name + " asks for a network rule: " + rule + " · vmchamp filter")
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

// askItem is status's line of the open ask a; target is the -m that
// names the machine, if any.
func askItem(a *asks.Ask, target string) check.Item {
	return check.Item{Status: check.Warn, Label: "ask", Detail: "the machine asks for a rule: " + a.Rule, Hint: "vmchamp filter" + target + " · decide there"}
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
		if a := openAsk(p); a != nil {
			ui.Problem(w, ui.KindNote, p.Name+" asks for a network rule: "+a.Rule, "vmchamp filter -m "+p.Name+" · decide there")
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
// allowed until it stops go from the rules file, an open ask goes (its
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

// openAsk is p's open ask, nil if none (or unreadable).
func openAsk(p *project.Project) *asks.Ask {
	path, err := p.AskFile()
	if err != nil {
		return nil
	}
	f, err := asks.Read(path)
	if err != nil {
		return nil
	}
	return f.Open()
}
