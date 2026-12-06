package main

// What netd goes by while a rules file or a groups file has errors: a
// file with an error in any line is not gone by at all, its last
// version without errors stays in force (egress.WatchRules,
// egress.GlobalSource); without one since netd started, the rules deny
// everything and the groups file's groups are broken. vmchamp asks the
// running machine's netd (control command files) which it is.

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

// netdFiles is how the netd of p's running machine goes by its files
// (netd.QueryFiles); nil: none runs in network mode filtered, or it
// does not answer. A var for tests.
var netdFiles = func(ctx context.Context, p *project.Project) map[string]time.Time {
	ctl := netdControl(ctx, p)
	if ctl == "" {
		return nil
	}
	return queryFiles(ctx, ctl)
}

// netdFilesOf is netdFiles of the machine m.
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

// keepsWords is what netd goes by while the file what ("rules", or
// "groups": the global groups file) has errors, as got (netdFiles; nil:
// no netd in filtered) says.
func keepsWords(what string, got map[string]time.Time) string {
	t, ok := got[what]
	switch {
	case ok && !t.IsZero():
		return fmt.Sprintf("netd keeps the last good version (from %s) until it reads", t.Local().Format("15:04"))
	case ok && what == "rules":
		return "netd denies everything until it reads (it read none without errors since it started)"
	case ok:
		return "netd counts its groups as broken until it reads (it read none without errors since it started): an allow with one opens nothing, a deny with one takes everything"
	case what == "rules":
		return "no machine runs in filtered: one started now denies everything until it reads (netd keeps no last good version over a restart)"
	}
	return "no machine of this project runs in filtered: one started now counts its groups as broken until it reads (netd keeps no last good version over a restart)"
}

// globalKeepsWords is keepsWords for the global groups file, which the
// netd of every machine reads: got is that of the project at hand (nil:
// its machine does not run).
func globalKeepsWords(got map[string]time.Time) string {
	if got != nil {
		return keepsWords("groups", got) + " (in this project's machine; each running machine keeps the last version it read without errors)"
	}
	return "a running machine's netd keeps the last version it read without errors until it reads; one started now counts its groups as broken until then"
}

// ruleErrors are the errors of p's rules (egress.Parse) sorted for
// what to say: those of the rules file's lines, the global groups
// file's (with its lines), and the others of other levels (a feature,
// an unreadable global file).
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

// warnRuleErrors says on w the errors of p's rules (errs, of
// egress.Parse) and what netd goes by meanwhile (netd asked only if
// there are any); fix: the command that fixes the rules file.
func warnRuleErrors(ctx context.Context, p *project.Project, w io.Writer, errs []error, fix string) {
	if len(errs) == 0 {
		return
	}
	lines, global, others := ruleErrors(errs)
	got := netdFiles(ctx, p)
	// Group blocks first: errors (the file has rules only).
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
		ui.Warn(w, "%v: a rule with a group of it is broken until it reads (an allow opens nothing, a deny takes everything on its ports)", e)
	}
}
