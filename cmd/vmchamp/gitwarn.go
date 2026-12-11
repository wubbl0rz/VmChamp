package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Without clone the project dir is mounted read-write, .git with it: a
// program in the machine can plant hooks and config that the user's own
// git on the host runs later. vmchamp's own git is safe (hostgit); for the
// user's, start (before the session), stop and turning clone on scan .git
// (hostgit.Scan) and warn of entries new or changed since the last scan,
// which p.GitSeenFile records; while the machine runs, the bridge watches
// (gitwatch.go).

// gitMounts tells whether m mounts p's dir: not scratch, not cloned (as
// the machine was made, not as the settings say now).
func gitMounts(p *project.Project, m *engine.Machine) bool {
	return p.Dir != "" && m != nil && m.Labels[engine.SettingLabel("clone")] != "true"
}

// gitCheck scans p's .git and records what it found. could: a machine
// could write it since the last scan, so entries new or changed since
// then are warned of on w; else (cloned) the record is only brought up to
// date: what changed then was the user's.
func gitCheck(ctx context.Context, w io.Writer, p *project.Project, could bool) {
	if p.Dir == "" {
		return
	}
	path, err := p.GitSeenFile()
	if err != nil {
		return
	}
	cur, err := hostgit.Scan(ctx, p.Dir)
	if err != nil {
		if could {
			ui.Warn(w, "could not check %s for what git on this host would run: %v", filepath.Join(p.Dir, ".git"), err)
		}
		return
	}
	prev, had := hostgit.LoadSeen(path)
	if ch := hostgit.Diff(prev, cur); could && len(ch) > 0 {
		gitWarning(w, p.Name, ch, !had)
	}
	if !had || !hostgit.SameSeen(prev, cur) {
		fsutil.WriteFile(path, hostgit.SeenData(cur), 0o600)
	}
}

// startGitCould is gitCheck's could at start: whether a machine could have
// written p's .git. One made by this start (made) wrote nothing yet: with
// no record, the first check only records what is there (the repo's own
// hooks, husky's say), so a new project starts without a warning.
func startGitCould(p *project.Project, m *engine.Machine, made bool) bool {
	return gitMounts(p, m) && !(made && !gitRecorded(p))
}

// gitRecorded tells whether p's .git was checked before (GitSeenFile).
func gitRecorded(p *project.Project) bool {
	path, err := p.GitSeenFile()
	if err != nil {
		return false
	}
	_, had := hostgit.LoadSeen(path)
	return had
}

// gitShown is the most entries gitWarning lists.
const gitShown = 20

// gitWarning says which entries are new or changed; first: there was no
// record yet, so all are listed, without (new).
func gitWarning(w io.Writer, name string, ch []hostgit.Change, first bool) {
	if first {
		ui.Warn(w, "%s could write your .git, and git on this host would run programs from these entries in it:", name)
	} else {
		ui.Warn(w, "your .git changed while %s could write it, and git on this host would run programs from it:", name)
	}
	more := 0
	if len(ch) > gitShown {
		ch, more = ch[:gitShown], len(ch)-gitShown
	}
	lefts, width := make([]string, len(ch)), 0
	for i, c := range ch {
		l := ui.Clean(c.File)
		switch {
		case c.Key != "":
			l += "  " + ui.Clean(c.Key) + " = " + cutRunes(ui.Clean(c.Value), 40)
		case c.Value != "":
			l += "  " + cutRunes(ui.Clean(c.Value), 40)
		}
		lefts[i] = l
		width = max(width, utf8.RuneCountInString(l))
	}
	for i, c := range ch {
		tag := "(changed)"
		switch {
		case first:
			fmt.Fprintf(w, "  %s\n", lefts[i])
			continue
		case c.New:
			tag = "(new)"
		}
		fmt.Fprintf(w, "  %s%s   %s\n", lefts[i], strings.Repeat(" ", width-utf8.RuneCountInString(lefts[i])), tag)
	}
	if more > 0 {
		fmt.Fprintf(w, "  … and %d more\n", more)
	}
	if first {
		ui.Hint(w, "check them: a program in the machine may have written them; vmchamp warns again only when they change")
	} else {
		ui.Hint(w, "check them: a program in the machine may have written them")
	}
}

// cutRunes is s cut to n runes, "…" last if cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// gitPending is status's line for entries new or changed since the last
// scan; it records nothing.
func gitPending(ctx context.Context, p *project.Project) string {
	path, err := p.GitSeenFile()
	if err != nil || p.Dir == "" {
		return ""
	}
	cur, err := hostgit.Scan(ctx, p.Dir)
	if err != nil {
		return ""
	}
	prev, had := hostgit.LoadSeen(path)
	ch := hostgit.Diff(prev, cur)
	if len(ch) == 0 {
		return ""
	}
	var names []string
	for i, c := range ch {
		if i == 4 {
			names = append(names, fmt.Sprintf("%d more", len(ch)-4))
			break
		}
		names = append(names, ui.Clean(c.Name()))
	}
	since := "new or changed since the last check"
	if !had {
		since = "not checked before"
	}
	return fmt.Sprintf(".git has entries git on this host would run programs from, %s: %s", since, strings.Join(names, ", "))
}

func gitPendingHint(p *project.Project) string {
	return fmt.Sprintf("a program in the machine may have written them: ls -la %s; git -C %s config --local --list; start and stop warn of them and record them",
		shq.Word(filepath.Join(p.Dir, ".git", "hooks")), shq.Word(p.Dir))
}

// gitEntryNames are the names of the entries in p's .git that git on the
// host would run programs from, for unattended status.
func gitEntryNames(ctx context.Context, p *project.Project) []string {
	names := []string{}
	if p.Dir == "" {
		return names
	}
	cur, _ := hostgit.Scan(ctx, p.Dir)
	for _, e := range cur {
		names = append(names, e.Name())
	}
	return names
}
