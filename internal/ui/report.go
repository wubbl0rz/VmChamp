package ui

// The parts of a report, as docs/dev/output-style.md has them: key/value
// lines (KV, KVList), sections, tables, asides, and problems git-style
// (error:, warning:, hint:, the fix indented below).

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
)

// Problem kinds, for Problem: what the tag of its line says.
const (
	KindError   = "error"
	KindWarning = "warning"
	KindHint    = "hint"
	KindNote    = "note"
)

// Tag is the tag a problem's line starts with, git-style and coloured:
// "error:" red, "warning:" yellow, "hint:" and "note:" dim.
func Tag(kind string) string {
	switch kind {
	case KindError:
		return paint(bold+red, "error:")
	case KindWarning:
		return paint(bold+yellow, "warning:")
	case KindNote:
		return paint(dim, "note:")
	}
	return paint(dim, "hint:")
}

// Problem prints a problem git-style: "kind: what" on one line, then the
// fix, if any, indented on the next (Fix).
func Problem(w io.Writer, kind, what, fix string) {
	fmt.Fprintln(w, wrapIndent(Tag(kind)+" "+Safe(what), 0, 2))
	if fix != "" {
		Fix(w, fix)
	}
}

// Warn reports something to look at that is not an error, git-style:
// "warning: text".
func Warn(w io.Writer, f string, a ...any) {
	Problem(w, KindWarning, fmt.Sprintf(f, a...), "")
}

// WarnTo is Warn on w, a step's log (Task.Log): on a terminal above the
// task's line, which goes on, else a line of its own.
func WarnTo(w io.Writer, f string, a ...any) {
	if p, ok := w.(interface{ Print(func(io.Writer)) }); ok {
		p.Print(func(w io.Writer) { Warn(w, f, a...) })
		return
	}
	Warn(w, f, a...)
}

// Hint points at something worth doing: "hint: text".
func Hint(w io.Writer, f string, a ...any) {
	Problem(w, KindHint, fmt.Sprintf(f, a...), "")
}

// Error prints a fatal error, git-style: "error: err". A command that
// ends the message after ": " or "; " (SplitFix) goes on the next line,
// indented, as the fix.
// An Untrusted error (or one wrapping it) never has a fix line: its
// text holds a machine's or a project's words.
func Error(w io.Writer, err error) {
	if IsUntrusted(err) {
		Problem(w, KindError, err.Error(), "")
		return
	}
	what, fix := SplitFix(err.Error())
	Problem(w, KindError, what, fix)
}

// untrustedErr is an error whose text holds what a machine or a project
// dir said (Untrusted).
type untrustedErr struct{ err error }

func (u *untrustedErr) Error() string { return u.err.Error() }
func (u *untrustedErr) Unwrap() error { return u.err }

// Untrusted marks err as holding a machine's (or project dir's) words:
// Error never takes a fix line from it, or from an error wrapping it, so
// a machine printing "x: sudo …" makes no vmchamp advice of it.
func Untrusted(err error) error {
	if err == nil {
		return nil
	}
	return &untrustedErr{err}
}

// IsUntrusted tells whether err is, or wraps, an Untrusted error.
func IsUntrusted(err error) bool {
	var u *untrustedErr
	return errors.As(err, &u)
}

// SplitFix splits a one-line message "what: vmchamp cmd …" (or "what;
// run vmchamp …", or any command IsCommand knows: "what: sudo …") into
// what and the command that fixes it, a " · aside" after it; fix is ""
// if the message does not end in one.
func SplitFix(msg string) (what, fix string) {
	msg = escape.ReplaceAllString(msg, "") // a command in colour (ui.Cyan) all the same
	msg = strings.Map(func(r rune) rune {  // C1 controls too (U+009B is a CSI)
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, msg)
	if strings.Contains(msg, "\n") {
		return msg, ""
	}
	best := -1
	for _, sep := range []string{": ", "; "} {
		i := strings.LastIndex(msg, sep)
		if i < 0 || i < best {
			continue
		}
		rest := strings.TrimPrefix(msg[i+len(sep):], "run ")
		rest = strings.TrimSuffix(rest, " first")
		// The command (up to " · ", what follows is FixText's aside)
		// holds no ":" or ";": else it is prose about one.
		cmd, _, _ := strings.Cut(rest, " · ")
		if IsCommand(rest) && !strings.ContainsAny(cmd, ":;") {
			best, what, fix = i, msg[:i], rest
		}
	}
	if best < 0 {
		return msg, ""
	}
	return what, fix
}

// fixCommands are the first words of a fix that is a command to run:
// FixText colours it.
var fixCommands = []string{"vmchamp ", "sudo ", "chmod ", "rm ", "ssh-keygen ", "docker ", "podman ",
	"systemctl ", "unset ", "export ", "ssh ", "git ", "mkdir ", "colima ", "orbctl ", "open -a "}

// IsCommand tells whether s starts with a command to run.
func IsCommand(s string) bool {
	for _, c := range fixCommands {
		if strings.HasPrefix(s, c) {
			return true
		}
	}
	return false
}

// FixText is the fix of a problem as its line shows it: a command (up to
// " · ") in cyan, what follows as a dim aside; prose stays plain.
func FixText(fix string) string {
	if !IsCommand(fix) {
		return fix
	}
	cmd, rest, ok := strings.Cut(fix, " · ")
	if !ok {
		return Cyan(fix)
	}
	return Cyan(cmd) + Aside(rest)
}

// Fix prints the fix of the problem above it, indented 2: "  fix".
func Fix(w io.Writer, fix string) {
	fmt.Fprintln(w, wrapIndent(FixText(Safe(fix)), 2, 4))
}

// Wrap is s on a terminal broken at its spaces to the terminal's width,
// the lines after the first indented by more: for a long report header.
// It breaks before a " · " where it can, keeping an aside whole.
func Wrap(s string, more int) string {
	n := termWidth() - 1 - more
	if !color || n < 20 || Visible(s) <= termWidth()-1 {
		return s
	}
	var parts []string
	for _, w := range strings.Split(s, " ") {
		if len(parts) == 0 || escape.ReplaceAllString(w, "") == "·" {
			parts = append(parts, w)
		} else {
			parts[len(parts)-1] += " " + w
		}
	}
	var lines []string
	line := ""
	for _, p := range parts {
		switch {
		case line == "":
			line = p
		case Visible(line)+1+Visible(p) > n:
			lines = append(lines, line)
			line = p
		default:
			line += " " + p
		}
	}
	for _, l := range append(lines, line) {
		if Visible(l) > n {
			// An aside too long for a line: at its words.
			return wrapIndent(s, 0, more)
		}
	}
	return strings.Join(append(lines, line), "\n"+strings.Repeat(" ", more))
}

// wrapIndent is s after first spaces, broken at its spaces (wrapVisible)
// on a terminal, the lines after the first indented by more: a long
// problem broke mid-word at the terminal's edge, under the tags.
func wrapIndent(s string, first, more int) string {
	lead := strings.Repeat(" ", first)
	if !color {
		return lead + s
	}
	lines := wrapVisible(s, termWidth()-1-max(first, more))
	return lead + strings.Join(lines, "\n"+strings.Repeat(" ", more))
}

// Problems is the writer of a report's problems, which follow its facts
// on w: the first one written gets a blank line before it; none written,
// no blank line.
func Problems(w io.Writer) io.Writer { return &problems{w: w} }

type problems struct {
	w       io.Writer
	started bool
}

func (p *problems) Write(b []byte) (int, error) {
	if !p.started && len(b) > 0 {
		p.started = true
		if _, err := io.WriteString(p.w, "\n"); err != nil {
			return 0, err
		}
	}
	return p.w.Write(b)
}

// Aside is s as a value's extra information: " · s", dim; "" for "".
func Aside(s string) string {
	if s == "" {
		return ""
	}
	return " " + paint(dim, "· "+s)
}

// kvMin is the least width of the key column of KV lines.
const kvMin = 10

// KV prints an aligned detail line, "    key         value": the key dim
// in a column of at least 10, then two spaces. A block whose keys are
// longer aligns them all with KVList.
func KV(w io.Writer, key, f string, a ...any) {
	kvLine(w, key, kvMin, fmt.Sprintf(f, a...))
}

func kvLine(w io.Writer, key string, width int, v string) {
	// A value of several lines (one per device) and, on a terminal, a
	// long one go on under the value, not at the line's start under the
	// keys.
	var lines []string
	for _, l := range strings.Split(v, "\n") {
		if color {
			lines = append(lines, wrapVisible(l, termWidth()-1-4-width-2)...)
		} else {
			lines = append(lines, l)
		}
	}
	v = strings.Join(lines, "\n"+strings.Repeat(" ", 4+width+2))
	fmt.Fprintf(w, "    %s  %s\n", paint(dim, fmt.Sprintf("%-*s", width, key)), v)
}

// wrapVisible breaks s, which may hold colours, into lines of at most n
// visible runes at its spaces; a word longer than n gets a line of its
// own. A colour goes on over the break, as the terminal keeps it.
func wrapVisible(s string, n int) []string {
	if n < 20 || Visible(s) <= n {
		return []string{s}
	}
	var lines []string
	line := ""
	for _, word := range strings.Split(s, " ") {
		switch {
		case line == "":
			line = word
		case Visible(line)+1+Visible(word) > n:
			lines = append(lines, line)
			line = word
		default:
			line += " " + word
		}
	}
	return append(lines, line)
}

// KVList is a block of KV lines, its key column as wide as its widest
// key (at least 10): Add the lines, then Write them.
type KVList struct{ rows [][2]string }

// Add adds a line.
func (l *KVList) Add(key, f string, a ...any) {
	l.rows = append(l.rows, [2]string{key, fmt.Sprintf(f, a...)})
}

// Len is how many lines l has.
func (l *KVList) Len() int { return len(l.rows) }

// Write prints the lines on w.
func (l *KVList) Write(w io.Writer) {
	width := kvMin
	for _, r := range l.rows {
		width = max(width, len([]rune(r[0])))
	}
	for _, r := range l.rows {
		kvLine(w, r[0], width, r[1])
	}
}

// Section prints the title of an optional block of a report, bold, lower
// case and flush left, after a blank line.
func Section(w io.Writer, title string) {
	fmt.Fprintf(w, "\n%s\n", Bold(title))
}

// Table prints rows in columns under head: the head dim (write it lower
// case), every line indented 2, two spaces between columns, the columns
// in right right-aligned (numbers), a line cut to the terminal's width on
// a terminal. Cells may hold colours. On a terminal too narrow, a long
// middle column is cut (…) first, so the last one keeps some room.
func Table(w io.Writer, head []string, rows [][]string, right ...int) {
	all := append([][]string{head}, rows...)
	width := make([]int, len(head))
	for _, r := range all {
		for i, c := range r {
			if i < len(width) {
				width[i] = max(width[i], Visible(c))
			}
		}
	}
	if color {
		squeeze(width, right, termWidth())
	}
	for n, r := range all {
		var b strings.Builder
		for i, c := range r {
			gap := ""
			if i < len(width) {
				if i < len(width)-1 {
					c = CutVisible(c, width[i])
				}
				gap = strings.Repeat(" ", max(width[i]-Visible(c), 0))
			}
			switch {
			case slices.Contains(right, i):
				b.WriteString(gap + c)
			case i == len(r)-1:
				b.WriteString(c)
			default:
				b.WriteString(c + gap)
			}
			if i < len(r)-1 {
				b.WriteString("  ")
			}
		}
		line := "  " + strings.TrimRight(b.String(), " ")
		if color {
			line = CutVisible(line, termWidth())
		}
		if n == 0 {
			line = paint(dim, line)
		}
		fmt.Fprintln(w, line)
	}
}

// tableLast is the room Table's squeeze keeps for the last column, if
// it is that wide.
const tableLast = 24

// squeeze narrows width's middle columns (not the first, not right's,
// not the last) for the line to fit tw with the last column at least
// tableLast wide (or as wide as it is): the widest one first, none below
// 8. A column cut once (the requires of a feature) left the last one
// (its summary) nothing but "…".
func squeeze(width []int, right []int, tw int) {
	n := len(width)
	if n < 3 {
		return
	}
	used := 2 + 2*(n-1)
	for _, x := range width[:n-1] {
		used += x
	}
	over := used + min(width[n-1], tableLast) - tw
	for over > 0 {
		wide := -1
		for i := 1; i < n-1; i++ {
			if !slices.Contains(right, i) && width[i] > 8 && (wide < 0 || width[i] > width[wide]) {
				wide = i
			}
		}
		if wide < 0 {
			return
		}
		width[wide]--
		over--
	}
}

// termWidth is the terminal's width, for Table; a var for tests.
var termWidth = width

// Visible is how many runes s shows on the terminal: without colours.
func Visible(s string) int { return len([]rune(escape.ReplaceAllString(s, ""))) }

// CutVisible shortens s, which may hold colours, to n visible runes,
// ending it with "…" (and a reset, on a terminal) when it had more.
func CutVisible(s string, n int) string {
	if Visible(s) <= n {
		return s
	}
	var b strings.Builder
	shown := 0
	for len(s) > 0 {
		if loc := escape.FindStringIndex(s); loc != nil && loc[0] == 0 {
			b.WriteString(s[:loc[1]])
			s = s[loc[1]:]
			continue
		}
		r := []rune(s)[0]
		if shown >= n-1 {
			b.WriteString("…")
			if color {
				b.WriteString(reset)
			}
			return b.String()
		}
		b.WriteRune(r)
		shown++
		s = s[len(string(r)):]
	}
	return b.String()
}

// Green is s in green, for a word of a report that says all is well.
func Green(s string) string { return paint(green, s) }

// Yellow is s in yellow, for a word of a report to look at.
func Yellow(s string) string { return paint(yellow, s) }

// Red is s in red, for a word of a report that says something is wrong.
func Red(s string) string { return paint(red, s) }
