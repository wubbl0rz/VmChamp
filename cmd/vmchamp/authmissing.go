package main

import (
	"context"
	"io"
	"slices"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// toolThereWait bounds the look into the machine for a tool.
const toolThereWait = 5 * time.Second

// toolMissingCode is toolThereScript's exit code for "not there".
const toolMissingCode = 3

// toolThereScript looks for the program $1 where a shell of the machine's
// user finds it: its PATH, ~/.local/bin, mise's shims, devbox's global
// packages.
const toolThereScript = `h="$(getent passwd "$(id -un)" | cut -d: -f6)"; PATH="$h/` + claudeShims + `:$h/.local/bin:$h/.local/share/devbox/global/default/.devbox/nix/profile/default/bin:$h/.nix-profile/bin:$PATH"; command -v "$1" >/dev/null || exit 3`

// toolMissing tells whether tool is not in p's running machine; false when
// it does not run or does not say.
var toolMissing = func(ctx context.Context, p *project.Project, tool string) bool {
	ctx, cancel := context.WithTimeout(ctx, toolThereWait)
	defer cancel()
	m, err := findVM(ctx, p, savedBackend(p), io.Discard)
	if err != nil || m == nil || !m.Running() || takenBy(p, m) != "" {
		return false
	}
	return toolMissingIn(ctx, engine.BackendOf(m), p, tool)
}

// toolMissingIn is toolMissing in the running machine of p on b.
func toolMissingIn(ctx context.Context, b engine.Backend, p *project.Project, tool string) bool {
	err := b.Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", toolThereScript, "sh", tool}, Stdout: io.Discard, Stderr: io.Discard})
	return exitCode(err) == toolMissingCode
}

// toolMissingHint says on w that tool (claude, codex) is not in the
// machine: the vendor's page, and as an example the command that fits its
// features. Nothing is installed.
func toolMissingHint(w io.Writer, tool string, features []string) {
	what, page, example := plan.ToolMissing(tool, features)
	ui.Problem(w, ui.KindHint, what, page)
	if example != "" {
		ui.Fix(w, plan.ToolExample+ui.Cyan(example))
	}
}

// toolMissingHints is toolMissingHint after auth add, for each of tools
// that is not in the running machine. One that does not run gets it at its
// next start (startToolHint).
func toolMissingHints(ctx context.Context, w io.Writer, p *project.Project, s *settings.Settings, tools []string) {
	for _, t := range []string{"claude", "codex"} {
		if slices.Contains(tools, t) && toolMissing(ctx, p, t) {
			toolMissingHint(w, t, s.FeatureNames())
		}
	}
}

// hadLogins tells whose login p's machine had before this start; none for
// one just made: the note may be of a machine of that name before it. To
// ask before the bridge starts, which hands a container the login (and
// notes it) sooner than the start does.
func hadLogins(p *project.Project, made bool) map[loginNotes]bool {
	had := map[loginNotes]bool{}
	for _, n := range []loginNotes{claudeNotes, codexNotes} {
		_, ok := n.markLoad(p.VM())
		had[n] = ok && !made
	}
	return had
}

// startToolHint is toolMissingHint at a start, once: at the one that first
// hands the machine m the login of n (had: hadLogins).
// Later the shell says it, when the tool is typed (plan's notFoundScript).
func startToolHint(ctx context.Context, t *ui.Task, n loginNotes, had bool, p *project.Project, s *settings.Settings, m *engine.Machine) {
	if mark, ok := n.markLoad(p.VM()); had || !ok || mark.Own {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, toolThereWait)
	defer cancel()
	if toolMissingIn(ctx, engine.BackendOf(m), p, string(n)) {
		t.Print(func(w io.Writer) { toolMissingHint(w, string(n), s.FeatureNames()) })
	}
}
