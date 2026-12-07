package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"time"
)

// Task is the one line a longer command such as start shows while it works.
// On a terminal it is a Spinner with one clock from the start of the
// command, what it does now as the title. Elsewhere it is a line per
// phase, "name: phase". Warnings go above it and stay.
type Task struct {
	name  string
	sp    *Spinner
	phase string
	start time.Time // moves on by the time questions wait, see Ask
	// out and log: NewLineTask's (nil: os.Stdout).
	out, log io.Writer
	quiet    bool // NewQuietTask's: Log nowhere (its phases go to out, io.Discard)
}

// NewLineTask is a Task that is never a spinner, for tasks that run side
// by side: each phase a line "name: phase" on out (which they share:
// whole lines only), what the steps report (Log, Print) to log.
func NewLineTask(name string, start time.Time, out, log io.Writer) *Task {
	return &Task{name: name, start: start, out: out, log: log}
}

// NewQuietTask is a Task that shows nothing of its own, for a command
// run under another view (the filter view's m): no spinner, no phases,
// what the steps report along the way (Log) nowhere; only what stays
// (Print, Warn, Hint) goes to w.
func NewQuietTask(name string, start time.Time, w io.Writer) *Task {
	return &Task{name: name, start: start, out: io.Discard, log: w, quiet: true}
}

// NewTask starts the line of name's command, which began at start.
func NewTask(name string, start time.Time) *Task {
	t := &Task{name: name, start: start}
	if live {
		t.sp = NewSpinner(os.Stdout)
		t.sp.Since(start)
	}
	return t
}

// Spinner is the task's spinner, for a step that shows more of its own
// on it, such as a build. Nil when not Live.
func (t *Task) Spinner() *Spinner { return t.sp }

// Phase shows what the command does now.
func (t *Task) Phase(f string, a ...any) {
	t.phase = fmt.Sprintf(f, a...)
	if t.sp != nil {
		t.sp.Set(t.phase)
		return
	}
	fmt.Fprintf(orStdout(t.out), "%s: %s\n", t.name, t.phase)
}

// Detail shows d after the phase, dimmed. Elsewhere it shows nothing.
func (t *Task) Detail(d string) {
	if t.sp != nil {
		t.sp.Detail(d)
	}
}

// Log is a writer for what a step reports along the way, such as the
// lines of ui.Sub: each line the detail on a terminal, else a line of its
// own.
func (t *Task) Log() io.Writer {
	if t.quiet {
		return io.Discard
	}
	if t.sp != nil {
		return t.sp.Details()
	}
	return orStdout(t.log)
}

// Print writes lines that stay, above the task's line.
func (t *Task) Print(f func(w io.Writer)) {
	if t.sp != nil {
		t.sp.Print(f)
		return
	}
	f(orStdout(t.log))
}

// Warn is Warn above the task's line.
func (t *Task) Warn(f string, a ...any) {
	t.Print(func(w io.Writer) { Warn(w, f, a...) })
}

// Hint is Hint above the task's line.
func (t *Task) Hint(f string, a ...any) {
	t.Print(func(w io.Writer) { Hint(w, f, a...) })
}

// Pause takes the task's line away, for a question or output that goes
// to the terminal as it comes. The func it returns shows it again.
func (t *Task) Pause() (resume func()) {
	if t.sp == nil {
		return func() {}
	}
	t.sp.Finish(func(io.Writer) {})
	return func() { t.sp.Set(t.phase) }
}

// Ask is Pause for a question: the time it waits for an answer counts
// neither on the clock nor in Elapsed. Pause alone, for output, keeps the
// clock going.
func (t *Task) Ask() (resume func()) {
	unpause, asked := t.Pause(), time.Now()
	return func() {
		t.start = t.start.Add(time.Since(asked))
		if t.sp != nil {
			t.sp.Since(t.start)
		}
		unpause()
	}
}

// Elapsed is the time since the task's start, without its questions (Ask).
func (t *Task) Elapsed() time.Duration { return time.Since(t.start) }

// Stop removes the task's line for good; what was printed above stays.
func (t *Task) Stop() {
	if t.sp != nil {
		t.sp.Stop()
	}
}

// Out is where a step shows its lines without the spinner (a build's
// steps): stdout, a NewLineTask's out with "name: " before each line.
func (t *Task) Out() io.Writer {
	if t.out == nil {
		return os.Stdout
	}
	return &prefixWriter{prefix: t.name + ": ", w: t.out}
}

// prefixWriter writes each whole line to w with prefix before it, in
// one write; a last line without its newline waits for it.
type prefixWriter struct {
	prefix string
	w      io.Writer
	buf    []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		line := append([]byte(p.prefix), p.buf[:i+1]...)
		p.buf = p.buf[i+1:]
		if _, err := p.w.Write(line); err != nil {
			return len(b), err
		}
	}
}

// orStdout is w, os.Stdout if nil.
func orStdout(w io.Writer) io.Writer {
	if w == nil {
		return os.Stdout
	}
	return w
}
