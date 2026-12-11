package main

// Notes at the top of a file vmchamp opens in the editor (custom setup,
// self config edit, features new/edit): lines starting with editNote,
// a comment in each of these files, taken out again before the file is
// checked and saved.

import (
	"fmt"
	"io"
	"strings"
)

// editNote starts each note line.
const editNote = "# vmchamp: "

// noteLines is note as editNote lines, with how to go on.
func noteLines(note string) string {
	var b strings.Builder
	b.WriteString(editNote + "not saved: fix this, or close without a change to keep the previous one:\n")
	for l := range strings.SplitSeq(note, "\n") {
		b.WriteString(editNote + "  " + l + "\n")
	}
	return b.String()
}

// resetLines says at the top of a file the user emptied that it is the
// default again.
const resetLines = editNote + "you emptied the file: this is the default again. Change it,\n" +
	editNote + "or close without a change to save the default (these lines go).\n"

// emptied tells whether text, without its notes, is blanks only.
func emptied(text string) bool {
	return strings.TrimSpace(withoutNotes(text)) == ""
}

// sayReset is the terminal's line for what (e.g. "custom setup") emptied.
func sayReset(w io.Writer, what string) {
	fmt.Fprintf(w, "%s emptied: the default is back in the editor\n", what)
}

// withoutNotes is text without the editNote lines at its top.
func withoutNotes(text string) string {
	for strings.HasPrefix(text, editNote) {
		_, rest, ok := strings.Cut(text, "\n")
		if !ok {
			return ""
		}
		text = rest
	}
	return text
}
