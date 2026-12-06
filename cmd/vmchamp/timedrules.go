package main

// Timed rules: vmchamp filter add --for DUR <rule> allows something
// only for a while. Not in the rules file (that stays the user's): in
// vmchamp's own file beside it (project.TimedRulesFile, egress.ParseTimed)
// with each rule's end. The machine's netd reads it with the rules and
// puts the timed rules in force before the file's rules (a timed allow
// means "let this through now": it wins over a deny of the file), each
// until its end by the wall clock, then not any more by itself (also if
// no vmchamp runs then; a stop does not stop the clock). filter lists
// them as t1, t2, …; filter rm t1 ends one early; adding one there
// already sets its end anew.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// timedNow is the clock of the timed rules; a var for tests.
var timedNow = time.Now

// readTimed is p's timed rules file (its path) and the rules in it,
// over ones too.
func readTimed(p *project.Project) (string, []egress.TimedRule, error) {
	path, err := p.TimedRulesFile()
	if err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil, nil
	}
	if err != nil {
		return path, nil, err
	}
	return path, egress.ParseTimed(b), nil
}

// projectTimed are p's timed rules in force now (none if the file does
// not read).
func projectTimed(p *project.Project) []egress.TimedRule {
	_, ts, _ := readTimed(p)
	return egress.ActiveTimed(ts, timedNow())
}

// writeTimed replaces p's timed rules file at path by ts without those
// over at now; none left: the file goes.
func writeTimed(path string, ts []egress.TimedRule, now time.Time) error {
	ts = egress.ActiveTimed(ts, now)
	if len(ts) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeRules(path, egress.FormatTimed(ts))
}

// untilWords is "until 10:42, 8 min left" for the end until.
func untilWords(until, now time.Time) string {
	return fmt.Sprintf("until %s (%s left)", until.Local().Format("15:04"), leftText(until.Sub(now)))
}

// timedAdd is filter add --for dur: rule (an allow) in force for dur
// from now, before the file's rules, in p's timed rules; one there
// already gets its end anew (the last word counts: longer or shorter).
// The rules file does not change.
func timedAdd(p *project.Project, w io.Writer, rule string, dur time.Duration, verbose bool) error {
	if strings.ContainsAny(rule, "\n\r") {
		return errors.New("a rule is one line")
	}
	if strings.Contains(rule, "#") {
		return errNoteInRule
	}
	text := rule
	_, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	rs, _ := parseRules(p, b)
	r, err := rs.ParseLine(text)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(text), err)
	}
	if err := egress.CheckTimed(r); err != nil {
		return fmt.Errorf("%s: %w", r.Text, err)
	}
	if i := slices.IndexFunc(rs.List(), func(o egress.Rule) bool { return o.Text == r.Text }); i >= 0 {
		return fmt.Errorf("%s is rule %d of the rules file already, for good (vmchamp filter)", r.Text, i+1)
	}
	path, ts, err := readTimed(p)
	if err != nil {
		return err
	}
	now := timedNow()
	ts = egress.ActiveTimed(ts, now)
	until := now.Add(dur).Truncate(time.Second)
	i := slices.IndexFunc(ts, func(t egress.TimedRule) bool { return t.Text == r.Text })
	var was time.Time
	if i >= 0 {
		was, ts[i].Until = ts[i].Until, until
	} else {
		ts = append(ts, egress.TimedRule{Until: until, Text: r.Text})
		i = len(ts) - 1
	}
	if err := writeTimed(path, ts, now); err != nil {
		return err
	}
	wt, _ := rs.WithTimed(ts, now)
	added := r
	if k := slices.IndexFunc(wt.Timed(), func(o egress.Rule) bool { return o.Text == r.Text }); k >= 0 {
		added = wt.Timed()[k]
	}
	ref := egress.TimedRef(i)
	what := "allowed for " + durText(dur)
	if !was.IsZero() {
		what = fmt.Sprintf("%s again (was until %s)", what, was.Local().Format("15:04"))
	}
	fmt.Fprintf(w, "%s: %s%s\n", what, r.Text, ui.Aside(ruleWords(wt, added)))
	fmt.Fprintf(w, "  timed rule %s, %s; before the rules file's rules, which stay as they are; a running machine goes by it within a second, it ends by itself\n", ref, untilWords(until, now))
	for _, s := range wt.SharedHosts() {
		if s.Rule.Timed == i+1 {
			sharedHostHint(w, s, verbose)
		}
	}
	if one, _ := egress.Parse([]byte(r.Text), ruleSources(p)); len(one.ResolverRules()) > 0 {
		ui.Warn(w, "timed rule %s (%s) opens an outside resolver: what it answers opens no address, but DNS to it is a way out past the rules (a DNS tunnel)", ref, r.Text)
	}
	wildcardHint(w, r)
	ui.Problem(w, ui.KindHint, "it ends by itself, or early", "vmchamp filter rm "+ref)
	modeHint(p, w)
	return nil
}

// timedRm removes p's timed rules refs (t1, …: by their numbers now) or
// of the text want (normalised), saying each on w; none matched: false.
func timedRm(p *project.Project, w io.Writer, refs []int, want string) (bool, error) {
	path, ts, err := readTimed(p)
	if err != nil {
		return false, err
	}
	now := timedNow()
	ts = egress.ActiveTimed(ts, now)
	var keep []egress.TimedRule
	removed := false
	for i, t := range ts {
		if slices.Contains(refs, i+1) || want != "" && t.Text == want {
			fmt.Fprintf(w, "removed timed rule %s: %s (it was in force %s)\n", egress.TimedRef(i), t.Text, untilWords(t.Until, now))
			removed = true
			continue
		}
		keep = append(keep, t)
	}
	if !removed {
		return false, nil
	}
	return true, writeTimed(path, keep, now)
}

// timedList writes p's timed rules in force (rs: with them, Rules.WithTimed)
// as filter lists them: their own section after the file's rules.
func timedList(p *project.Project, w io.Writer, rs *egress.Rules, textWidth int) {
	act := projectTimed(p)
	if len(act) == 0 {
		return
	}
	now := timedNow()
	_, errs := rs.WithTimed(act, now)
	fmt.Fprintln(w, ui.Dim("timed rules, before the rules above (they win), each ends by itself:"))
	byRef := map[string]egress.Rule{}
	for _, r := range rs.Timed() {
		byRef[r.Ref()] = r
	}
	width := len(egress.TimedRef(len(act) - 1))
	for i, t := range act {
		ref := egress.TimedRef(i)
		note := "timed · " + untilWords(t.Until, now)
		words := ""
		if r, ok := byRef[ref]; ok {
			words = ruleWords(rs, r) + " · "
		}
		for _, e := range errs {
			if e.Ref == ref {
				words = fmt.Sprintf("does not read now (%v): it opens nothing · ", e.Err)
			}
		}
		fmt.Fprintf(w, "  %*s  %-*s  %s\n", width, ref, textWidth, t.Text, ui.Dim(words+note))
	}
}

// timedCountWords is " + 1 timed" for rs's timed rules ("": none).
func timedCountWords(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" + %d timed", n)
}
