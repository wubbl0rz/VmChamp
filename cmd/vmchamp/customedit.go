package main

// Editing a project's custom setup (vmchamp setup's row "custom setup"):
// a copy is edited, checked when the editor closes (custom.Check) and
// only then put in place, so the file is never one that does not parse.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/custom"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// customNote starts the lines editCustom puts at the top of the copy
// to say what is wrong with it; they are taken out again before the
// check.
const customNote = "# vmchamp: "

// editCustom lets the user edit p's custom setup in the editor (edit,
// runEditor in a terminal) and says on w how it ended, in one line:
//   - closed unchanged (or the editor failed): nothing saved;
//   - changed and good: saved, put in place of the file at once;
//   - changed and not good (custom.Check): the editor again, the error
//     at the top as comments; closed unchanged then: the previous one
//     stays;
//   - emptied: the template, in the editor again; closed so: saved.
func editCustom(ctx context.Context, w io.Writer, p *project.Project, edit func(path string) error) error {
	path, err := p.SafeCustomFile()
	if err != nil {
		return err
	}
	cur, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cur, err = []byte(custom.Template), nil
	}
	if err != nil {
		return err
	}
	old, oldErr := custom.Parse(string(cur))
	dir, err := os.MkdirTemp("", "vmchamp-custom-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	copyPath := filepath.Join(dir, filepath.Base(path))
	text, note, template := string(cur), "", false
	for {
		give := text
		if note != "" {
			give = noteLines(note) + text
		}
		if err := os.WriteFile(copyPath, []byte(give), 0o600); err != nil {
			return err
		}
		eerr := edit(copyPath)
		b, rerr := os.ReadFile(copyPath)
		unchanged := eerr != nil || rerr != nil || string(b) == give
		switch {
		case unchanged && template:
			// Emptied, the template given back and taken as it is.
			b = []byte(custom.Template)
		case unchanged && note != "":
			fmt.Fprintln(w, "custom setup not saved: the previous one stays")
			return nil
		case unchanged:
			fmt.Fprintln(w, "custom setup unchanged: nothing saved")
			return nil
		}
		got := withoutNotes(string(b))
		if strings.TrimSpace(got) == "" {
			text, note, template = custom.Template, "", true
			continue
		}
		sc, err := custom.Check(got)
		if err != nil {
			text, note, template = got, err.Error(), false
			continue
		}
		if err := writeCustom(path, got); err != nil {
			return err
		}
		fmt.Fprintln(w, customSaved(old, oldErr, got, sc))
		return nil
	}
}

// noteLines is note as customNote lines, with how to go on.
func noteLines(note string) string {
	var b strings.Builder
	b.WriteString(customNote + "not saved: fix this, or close without a change to keep the previous one:\n")
	for l := range strings.SplitSeq(note, "\n") {
		b.WriteString(customNote + "  " + l + "\n")
	}
	return b.String()
}

// withoutNotes is text without the customNote lines at its top.
func withoutNotes(text string) string {
	for strings.HasPrefix(text, customNote) {
		_, rest, ok := strings.Cut(text, "\n")
		if !ok {
			return ""
		}
		text = rest
	}
	return text
}

// writeCustom puts text in place of the custom setup at path, at once
// (a new file renamed over it).
func writeCustom(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// customSaved is the line that says what a saved custom setup sc means
// (text) for the next start, against old (oldErr: the file did not
// parse). A run_layer emptied makes a new machine too (without its
// layer).
func customSaved(old custom.Script, oldErr error, text string, sc custom.Script) string {
	lh, uh := custom.Hash(sc.LayerBody), custom.Hash(sc.UserBody)
	layer := oldErr != nil || custom.Hash(old.LayerBody) != lh
	user := oldErr != nil || custom.Hash(old.UserBody) != uh
	switch {
	case text == custom.Template && !layer:
		return "custom setup saved: the empty template (nothing runs)"
	case layer && user && uh == "":
		return "custom setup saved: run_layer changed, the next start rebuilds the machine; run_user is empty, it no longer runs"
	case layer && user:
		return "custom setup saved: run_layer and run_user changed, the next start rebuilds the machine"
	case layer:
		return "custom setup saved: run_layer changed, the next start rebuilds the machine"
	case user && uh == "":
		return "custom setup saved: run_user is empty, it no longer runs"
	case user:
		return "custom setup saved: run_user changed, it runs at the next start"
	}
	return "custom setup saved: no change to what runs"
}

// customRow is setup's row of p's custom setup: empty or edited; → opens
// it in the editor (editCustom).
func customRow(ctx context.Context, p *project.Project) ui.Row {
	return ui.Row{
		Label: "custom setup",
		Value: func() string {
			path, err := p.CustomFile()
			if err == nil && custom.Edited(path) {
				return "edited"
			}
			return "empty"
		},
		Help: "→ opens your script for this project's machines in the editor: run_layer runs as root into a cached layer, run_user as you at the first start",
		Open: func() error {
			return editCustom(ctx, os.Stdout, p, func(path string) error { return runEditor(ctx, path) })
		},
	}
}
