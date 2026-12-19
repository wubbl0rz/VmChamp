package ui

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

var live = detectLive()

// detectLive tells whether stdout is a terminal that can redraw a line. Not
// color: NO_COLOR turns off the colors, not the spinner.
func detectLive() bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	_, err := unix.IoctlGetTermios(int(os.Stdout.Fd()), getTermios)
	return err == nil
}

// Redetect checks again whether stdout is a terminal (after os.Stdout
// changed); restore puts back what Live said before.
func Redetect() (restore func()) {
	old := live
	live = detectLive()
	return func() { live = old }
}

// Live reports whether stdout shows a Spinner. Elsewhere (a pipe, a log)
// callers print their output as it comes.
func Live() bool { return live }

var frames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

// Spinner is one line that redraws in place on a terminal:
// "⣻ title 0:42 · detail", cut to the width of the terminal. Use it only
// when Live; lines that stay go through Finish.
type Spinner struct {
	w      io.Writer
	mu     sync.Mutex
	title  string
	detail string
	// outputAt is when detail, a line of a command's output (Output), came;
	// zero: no such line.
	outputAt time.Time
	since    time.Time
	fixed    bool // since stays: Set does not restart the clock
	frame    int
	shown    bool // the line is on screen
	now      func() time.Time
	stop     chan struct{}
	done     chan struct{}
}

// NewSpinner starts a spinner on w, showing nothing until Set.
func NewSpinner(w io.Writer) *Spinner {
	s := newSpinner(w, time.Now)
	go s.loop()
	return s
}

func newSpinner(w io.Writer, now func() time.Time) *Spinner {
	return &Spinner{w: w, now: now, stop: make(chan struct{}), done: make(chan struct{})}
}

// loop redraws the line ten times a second on a timer of its own, not
// only on Set and Detail: the clock and the frame move on while a step
// prints nothing for a minute.
func (s *Spinner) loop() {
	defer close(s.done)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.tick()
		}
	}
}

// tick advances the frame and redraws the line.
func (s *Spinner) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frame = (s.frame + 1) % len(frames)
	s.draw()
}

// Set shows title, with the time since now (or since Since's) and no
// detail.
func (s *Spinner) Set(title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.title, s.detail, s.outputAt = Clean(title), "", time.Time{}
	if !s.fixed {
		s.since = s.now()
	}
	s.draw()
}

// Since makes the clock show the time since t, whatever Set shows: one
// clock over all of a longer job.
func (s *Spinner) Since(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.since, s.fixed = t, true
}

// Detail shows d after the title, dimmed: what is going on right now.
func (s *Spinner) Detail(d string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detail, s.outputAt = Clean(d), time.Time{}
}

// outputQuiet is how long a command may print nothing before Output's
// line shows how long it has been.
const outputQuiet = 2 * time.Second

// Output is Detail for the last line of a command's output: after
// outputQuiet without a new line it shows how long the command has been
// silent (dpkg, pacman can be for many seconds). The same line again does
// not restart that clock.
func (s *Spinner) Output(d string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d = Clean(d); d != s.detail || s.outputAt.IsZero() {
		s.detail, s.outputAt = d, s.now()
	}
}

// Details is a writer that shows each line written to it as the detail,
// such as the ones Sub writes: for a step that reports along the way.
func (s *Spinner) Details() io.Writer { return spinnerDetails{s} }

type spinnerDetails struct{ s *Spinner }

func (w spinnerDetails) Write(b []byte) (int, error) {
	for _, l := range strings.Split(string(b), "\n") {
		if l = Clean(l); l != "" {
			w.s.Detail(l)
		}
	}
	return len(b), nil
}

// Print is the spinner's Print, for WarnTo.
func (w spinnerDetails) Print(f func(w io.Writer)) { w.s.Print(f) }

// Print writes lines that stay above the spinner's line, such as a
// warning, and draws the line again below them.
func (s *Spinner) Print(f func(w io.Writer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clear()
	f(s.w)
	s.draw()
}

// Finish replaces the spinner's line with lines that stay, such as the OK
// of what it showed, and shows nothing until the next Set.
func (s *Spinner) Finish(f func(w io.Writer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clear()
	f(s.w)
	s.title, s.detail, s.outputAt = "", "", time.Time{}
}

// Stop removes the spinner's line. The spinner cannot be used again.
func (s *Spinner) Stop() {
	select {
	case <-s.stop:
		return
	default:
	}
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clear()
	s.title = ""
}

func (s *Spinner) clear() {
	if s.shown {
		fmt.Fprint(s.w, "\r\033[K")
		s.shown = false
	}
}

func (s *Spinner) draw() {
	if s.title == "" || isStopped(s.stop) {
		return
	}
	// The last column stays free: writing to it wraps on some terminals.
	room := width() - 1
	head := frames[s.frame] + " "
	elapsed := " " + clock(s.now().Sub(s.since))
	room -= len([]rune(head))
	title := Cut(s.title, room-len(elapsed))
	room -= len([]rune(title)) + len(elapsed)
	line := head + title + paint(dim, elapsed)
	if s.detail != "" && room > 8 {
		age := ""
		if q := s.now().Sub(s.outputAt); !s.outputAt.IsZero() && q >= outputQuiet {
			age = " " + quiet(q)
		}
		if room-3-len(age) < 8 {
			age = ""
		}
		line += paint(dim, " · "+Cut(s.detail, room-3-len(age))+age)
	}
	fmt.Fprint(s.w, "\r\033[K"+line)
	s.shown = true
}

func isStopped(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// clock formats d as m:ss.
func clock(d time.Duration) string {
	sec := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// quiet formats how long a command printed nothing: 9s, 1:05.
func quiet(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return clock(d)
}

// width is the width of the terminal on stdout, 80 if it cannot tell.
func width() int {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		return 80
	}
	return int(ws.Col)
}

// Width is the width of the terminal on stdout, 80 if it cannot tell.
func Width() int { return width() }

// Cut shortens s to n runes, ending it with "…" when it had more.
func Cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:max(n, 0)])
	}
	// One … only, where s has one at the cut.
	return strings.TrimRight(string(r[:n-1]), "…") + "…"
}

// escape matches an escape sequence as ECMA-48 and ISO 2022 have them: a
// CSI one (colors, cursor, "ESC [ ! p"), an OSC one (window title, links,
// systemd's 3008) or a DCS, SOS, PM or APC string with its text, ended by
// BEL or ST (or the line), one with intermediate bytes ("ESC ( B", a
// charset), any other two-byte one ("ESC 7", "ESC =", "ESC c") and an ESC
// left alone.
var escape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[ -/]+[0-~]|\x1b[0-~]|\x1b`)

// Plain makes s, one line of what a machine wrote, safe for the terminal
// with its indentation kept: no escape sequences, a space for each control
// character but a tab, no space at the end.
func Plain(s string) string {
	s = escape.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' {
			return ' '
		}
		return r
	}, s)
	return strings.TrimRight(s, " \t")
}

// Clean makes s safe for one line of the terminal: no escape sequences, a
// space for each tab or other control character, no format characters
// (bidi controls such as U+202E would show a name reversed, zero width
// ones hide), but the joiner of emoji; no space around it.
func Clean(s string) string {
	s = escape.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r) && r != 0x200d:
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// sgr is an escape sequence that sets colors, as paint's.
var sgr = regexp.MustCompile(`^\x1b\[[0-9;]*m$`)

// Safe makes s, a message that may carry a machine's text (an error with
// what it printed), safe for the terminal over several lines: no escape
// sequences but colors (OSC 52 would write the clipboard, others the
// title or the screen), and of those only text colors, bold, dim,
// italic, underline and their resets (not hidden, reverse, blink or a
// background: text that hides or poses as vmchamp's own); a space for
// each control character but newline and tab; no format characters
// (bidi controls, zero width ones) but the joiner of emoji.
func Safe(s string) string {
	s = escape.ReplaceAllStringFunc(s, func(e string) string {
		if sgr.MatchString(e) && plainSGR(e[2:len(e)-1]) {
			return e
		}
		return ""
	})
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\x1b': // ESC: only a color's is left
			return ' '
		case unicode.Is(unicode.Cf, r) && r != 0x200d:
			return -1
		}
		return r
	}, s)
}

// plainSGR tells whether the SGR parameters params (as in "1;36") only
// set text colors, bold, dim, italic, underline or reset them.
func plainSGR(params string) bool {
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		n, err := strconv.Atoi(cmp.Or(ps[i], "0"))
		switch {
		case err != nil:
			return false
		case n <= 4 || n == 22 || n == 23 || n == 24 || n == 39 || n >= 30 && n <= 37 || n >= 90 && n <= 97:
		case n == 38 && i+2 < len(ps) && ps[i+1] == "5":
			i += 2
		case n == 38 && i+4 < len(ps) && ps[i+1] == "2":
			i += 4
		default:
			return false
		}
	}
	return true
}
