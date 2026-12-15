package main

// While a rules or groups file has errors, netd ignores it and keeps its last
// error-free version (egress.WatchRules, egress.GlobalSource); without one
// since netd started, the rules deny everything and the global groups are
// broken. vmchamp asks the running netd which applies.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// netdFiles asks p's running netd which file versions it uses
// (netd.QueryFiles); nil if none runs filtered or it does not answer.
var netdFiles = func(ctx context.Context, p *project.Project) map[string]time.Time {
	ctl := netdControl(ctx, p)
	if ctl == "" {
		return nil
	}
	return queryFiles(ctx, ctl)
}

func netdFilesOf(ctx context.Context, m *engine.Machine) map[string]time.Time {
	if m == nil || !m.Running() {
		return nil
	}
	ctl, err := engine.NetdControl(ctx, m)
	if err != nil || ctl == "" {
		return nil
	}
	if _, err := os.Stat(ctl); err != nil {
		return nil
	}
	return queryFiles(ctx, ctl)
}

func queryFiles(ctx context.Context, ctl string) map[string]time.Time {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	got, err := netd.QueryFiles(ctx, ctl)
	if err != nil {
		return nil
	}
	return got
}

// keepsWords says what netd applies while the file what ("rules" or
// "groups") has errors; got nil means no netd in filtered mode.
func keepsWords(what string, got map[string]time.Time) string {
	t, ok := got[what]
	switch {
	case ok && !t.IsZero():
		return fmt.Sprintf("the machine keeps the last good version (from %s) until the file is fixed", t.Local().Format("15:04"))
	case ok && what == "rules":
		return "the machine denies everything until the file is fixed (it had no version without errors since it started)"
	case ok:
		return "the machine counts its groups as broken until the file is fixed (it had no version without errors since it started): an allow with one opens nothing, a deny with one takes everything"
	case what == "rules":
		return "no machine runs in filtered: one started now denies everything until the file is fixed (no last good version is kept over a restart)"
	}
	return "no machine of this project runs in filtered: one started now counts its groups as broken until the file is fixed (no last good version is kept over a restart)"
}

// globalKeepsWords: every netd reads the global groups file; got is the
// current project's (nil: its machine does not run).
func globalKeepsWords(got map[string]time.Time) string {
	if got != nil {
		return keepsWords("groups", got) + " (in the machine of this project; each running machine keeps the last version it read without errors)"
	}
	return "a running machine keeps the last version without errors until the file is fixed; one started now counts its groups as broken until then"
}

// ruleErrors sorts errs into rules-file lines, the global groups file, and
// the rest (features, an unreadable global file).
func ruleErrors(errs []error) (lines []error, global *egress.GroupsFileError, others []error) {
	for _, e := range errs {
		var gfe *egress.GroupsFileError
		switch {
		case lineOf(e) > 0:
			lines = append(lines, e)
		case errors.As(e, &gfe) && !gfe.Partial:
			global = gfe
		default:
			others = append(others, e)
		}
	}
	return lines, global, others
}

// warnRuleErrors prints errs and what netd applies meanwhile (asking netd
// only if there are errors); fix is the command that fixes the rules file.
func warnRuleErrors(ctx context.Context, p *project.Project, w io.Writer, errs []error, fix string) {
	if len(errs) == 0 {
		return
	}
	lines, global, others := ruleErrors(errs)
	got := netdFiles(ctx, p)
	for _, e := range lines {
		if errors.Is(e, egress.ErrGroupInRules) {
			ui.Problem(w, ui.KindError, "rules file "+e.Error(), "vmchamp filter groups")
		}
	}
	for _, e := range lines {
		if !errors.Is(e, egress.ErrGroupInRules) {
			ui.Warn(w, "%v", e)
		}
	}
	if len(lines) > 0 {
		ui.Problem(w, ui.KindWarning, "the rules file has errors: "+keepsWords("rules", got), fix)
	}
	if global != nil {
		for _, e := range global.Errs {
			ui.Warn(w, "%s: %v", global.What, e)
		}
		ui.Problem(w, ui.KindWarning, "the global groups file has errors: "+keepsWords("groups", got), "vmchamp filter groups")
	}
	for _, e := range others {
		var gfe *egress.GroupsFileError
		if errors.As(e, &gfe) {
			ui.Warn(w, "%v", e)
			continue
		}
		ui.Warn(w, "%v: a rule with a group of it is broken until it is fixed (an allow opens nothing, a deny takes everything on its ports)", e)
	}
}
