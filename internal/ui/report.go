package ui

// The parts of a report, as docs/dev/output-style.md has them: key/value
// lines (KV, KVList), sections, tables, asides, and problems git-style
// (error:, warning:, hint:, the fix indented below).

import (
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
	fmt.Fprintln(w, Tag(kind), Safe(what))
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
func Error(w io.Writer, err error) {
	what, fix := SplitFix(err.Error())
	Problem(w, KindError, what, fix)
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
	"systemctl ", "unset ", "export ", "ssh ", "git ", "mkdir "}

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
	fmt.Fprintf(w, "  %s\n", FixText(Safe(fix)))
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

// Help prints text indented below the line it is about: "  text".
func Help(w io.Writer, text string) {
	fmt.Fprintf(w, "  %s\n", text)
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
	fmt.Fprintf(w, "    %s  %s\n", paint(dim, fmt.Sprintf("%-*s", width, key)), v)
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
// a terminal. Cells may hold colours.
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
	for n, r := range all {
		var b strings.Builder
		for i, c := range r {
			gap := ""
			if i < len(width) {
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
