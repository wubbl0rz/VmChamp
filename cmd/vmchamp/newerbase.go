package main

// A newer base: the machine's image was replaced in its engine by a newer
// build of the same base (vmchamp self rebuild, or another project's 7-day
// question). Start asks like the 7-day question (y rebuild now, n ask next
// time, w not for 7 days); start --recreate takes it; status shows it.

import (
	"context"
	"fmt"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// newerBase returns the record of the newer base that replaced the image a
// machine was made of, with its engine and ref. None without engine or ref
// labels (another engine's image says nothing), or once the ref's record is
// gone.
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

// snoozed tells whether the user answered w within baseMaxAge.
func snoozed(b engine.Base, now time.Time) bool {
	w, err := time.Parse(time.RFC3339, b.Snoozed)
	return err == nil && now.Sub(w) < baseMaxAge
}

type newerAction int

const (
	newerNothing    newerAction = iota // none, or snoozed
	newerHint                          // running: only a hint
	newerAsk                           // stopped, in a terminal: the question
	newerTake                          // stopped, start --yes: taken
	newerKeep                          // stopped, start --no: kept, a hint
	newerNoTerminal                    // stopped, no terminal: an error naming --yes and --no
)

// newerBaseAction decides from ans (--yes/--no) and whether a terminal can ask.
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

// offerNewerBase asks whether to rebuild m on its newer base. y returns that
// base's ID as fresh and agreed, so m is replaced without asking again; n
// asks next start; w snoozes for baseMaxAge. --yes is y, --no is n with a
// hint; without a terminal and neither, it errors naming both. A running m
// only gets a hint: start never pulls it from under the user.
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

// canAsk is replaced by tests.
var canAsk = ui.Interactive

// newerBaseHint is for when start does not ask: m runs, or start --no.
func newerBaseHint(p *project.Project, m *engine.Machine) string {
	stop, start := recreateCommands(p)
	if m.Running() {
		start = stop + " && " + start
	}
	return fmt.Sprintf("a newer base is ready · %s rebuilds %s on it", ui.Cyan(start), p.Name)
}

// newerBaseText is status's image-line note: "" if none, dimmed when snoozed.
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
