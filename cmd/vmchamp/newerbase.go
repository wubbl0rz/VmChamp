package main

// A newer base: the image a machine was made of was replaced in its
// engine by a newer build of the same base (vmchamp self rebuild, or
// the 7-day question of another project's start). Start asks as the
// 7-day question does (y rebuild the machine on it now, n ask next
// time, w not for 7 days); start --recreate takes it without asking;
// status shows it on the image line.

import (
	"context"
	"fmt"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// newerBase returns the record of the base a machine of labels was made
// of once a newer image of the ref it was made of replaced it in its
// engine, and that engine and ref. Without engineLabel or refLabel there
// is none: another engine's image says nothing about it; nor once the
// record of its ref is gone (a base of other instructions replaced it).
func newerBase(labels map[string]string) (eng, ref string, b engine.Base, ok bool) {
	eng, ref, id := labels[engineLabel], labels[refLabel], labels[imageLabel]
	if eng == "" || ref == "" || id == "" {
		return "", "", engine.Base{}, false
	}
	b, ok = engine.LookupBase(eng, ref)
	if !ok || b.ID == "" || b.ID == id {
		return "", "", engine.Base{}, false
	}
	return eng, ref, b, true
}

// snoozed tells whether start was told (w) at now not to ask about b
// before baseMaxAge has passed: the 7-day question's record.
func snoozed(b engine.Base, now time.Time) bool {
	w, err := time.Parse(time.RFC3339, b.Snoozed)
	return err == nil && now.Sub(w) < baseMaxAge
}

// newerAction is what start does about a newer base for a machine.
type newerAction int

const (
	newerNothing    newerAction = iota // none, or snoozed
	newerHint                          // running: only a hint
	newerAsk                           // stopped, in a terminal: the question
	newerTake                          // stopped, start --yes: taken
	newerKeep                          // stopped, start --no: kept, a hint
	newerNoTerminal                    // stopped, no terminal: an error naming --yes and --no
)

// newerBaseAction is what start does about m's newer base b (ok: there
// is one) at now: ans, start's --yes or --no; interactive, a terminal to
// ask in.
func newerBaseAction(m *engine.Machine, b engine.Base, ok bool, ans answer, interactive bool, now time.Time) newerAction {
	switch {
	case !ok || snoozed(b, now):
		return newerNothing
	case m.Running():
		return newerHint
	case ans == answerYes:
		return newerTake
	case ans == answerNo:
		return newerKeep
	case !interactive:
		return newerNoTerminal
	}
	return newerAsk
}

// offerNewerBase asks, before start boots p's machine m, whether to
// rebuild it on the newer base of its ref (newerBase): y returns that
// base's ID as the image start made (fresh, as replaceReasons takes
// it) and agreed, so that m is replaced without asking again; n asks
// again at the next start; w records not to ask for baseMaxAge (the
// record's Snoozed, as offerRebuild's w); ans answerYes (start --yes)
// is y, answerNo (--no) n with the hint, and without a terminal (nor
// either) an error names --yes and --no. A running m (start never takes
// it away from under whoever works in it) gets a hint.
func offerNewerBase(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, ans answer) (fresh string, agreed bool, err error) {
	eng, ref, b, ok := newerBase(m.Labels)
	built, _ := time.Parse(time.RFC3339, b.Built)
	q := fmt.Sprintf("A newer base is ready (built %s). Rebuild %s on it now? %s", ui.Ago(built), p.Name, replaceLoss(p, m))
	switch newerBaseAction(m, b, ok, ans, canAsk(), time.Now()) {
	case newerNothing:
		return "", false, nil
	case newerHint, newerKeep:
		t.Hint("%s", newerBaseHint(p, m))
		return "", false, nil
	case newerTake:
		return b.ID, true, nil
	case newerNoTerminal:
		return "", false, wouldAsk("start", q, "--yes or --no")
	}
	a, err := askRebuild(ctx, t, q)
	if err != nil {
		return "", false, err
	}
	switch a {
	case "y":
		return b.ID, true, nil
	case "w":
		b.Snoozed = time.Now().UTC().Format(time.RFC3339)
		if err := engine.SetBase(eng, ref, b, false); err != nil {
			t.Warn("recording not to ask again: %v", err)
		}
	}
	return "", false, nil
}

// canAsk tells whether there is a terminal to ask in (ui.Interactive);
// tests replace it.
var canAsk = ui.Interactive

// newerBaseHint is start's hint at a newer base for p's machine m when
// it does not ask: m runs, or start --no.
func newerBaseHint(p *project.Project, m *engine.Machine) string {
	stop, start := recreateCommands(p)
	if m.Running() {
		start = stop + " && " + start
	}
	return fmt.Sprintf("a newer base is ready · %s rebuilds %s on it", ui.Cyan(start), p.Name)
}

// newerBaseText is what status says of a newer base on the image line:
// "" if there is none; dim beside it when start does not ask for now.
func newerBaseText(m *engine.Machine, now time.Time) string {
	if m == nil {
		return ""
	}
	_, _, b, ok := newerBase(m.Labels)
	if !ok {
		return ""
	}
	if snoozed(b, now) {
		return " · a newer base is ready " + ui.Dim("(snoozed: vmchamp start --recreate)")
	}
	return " · a newer base is ready"
}
