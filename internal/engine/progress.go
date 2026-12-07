package engine

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// tailLines is how much of a failed step's output Build shows.
const tailLines = 30

// progress shows a build. On a terminal (live) it is one spinner line, the
// step's title from plan.StepMarker and what it does now: the phase from
// plan.PhaseMarker and apt's status or else the last line of output. A
// finished step leaves nothing behind, a failed one shows the end of its
// output. A slow download (dlMeter) gets a warning and its rate on the
// line. Elsewhere it is a line per step; verbose, the output goes
// through as it comes, without apt's status lines. All of it, raw, goes
// to log.
type progress struct {
	// out gets the lines shown without the spinner (BuildOptions.Out).
	out     io.Writer
	mu      sync.Mutex
	live    bool
	verbose bool
	sp      *ui.Spinner
	log     io.Writer
	logPath string

	title   string
	phase   string
	apt     bool // the phase has apt's status: it alone is shown
	started time.Time
	tail    []string // the current step's last lines of output
	dl      *dlMeter // the step's downloads: a slow mirror's rate
}

// newProgress shows the build on sp, the command's line, which keeps its
// clock: one clock over the whole command, not one per step. Without sp
// (not a terminal, or verbose) it is a line per step.
func newProgress(sp *ui.Spinner, verbose bool, log io.Writer, logPath string) *progress {
	if log == nil {
		log = io.Discard
	}
	live := sp != nil && !verbose
	if !live {
		sp = nil
	}
	return &progress{live: live, sp: sp, verbose: verbose, log: log, logPath: logPath, out: os.Stdout, dl: newDLMeter("the build")}
}

// logf is imagebuilder's LogFn: the instructions, pulls, commits. Only
// verbose shows them.
func (p *progress) logf(f string, a ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	msg := fmt.Sprintf(f, a...)
	fmt.Fprintln(p.log, "--> "+msg)
	if p.verbose {
		ui.Sub(p.out, "%s", msg)
	}
}

// set shows a stretch of the build that is not a RUN step, such as the
// commit.
func (p *progress) set(what string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live {
		p.sp.Set(what)
	}
}

// start begins a RUN step, titled by the StepMarker it prints, which the
// instruction has (plan's quote, up to the next "'"), or else by the
// instruction.
func (p *progress) start(instruction string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phase, p.apt, p.tail, p.started = "", false, nil, time.Now()
	p.dl.reset()
	p.title = strings.TrimSpace(strings.TrimPrefix(instruction, "RUN"))
	if _, t, ok := strings.Cut(instruction, plan.StepMarker); ok {
		t, _, _ = strings.Cut(t, "'")
		p.title = ui.Clean(t)
	}
	p.show()
}

// show puts the step on the spinner, or else on a line of its own. No
// "[2/7]": the steps take very different times.
func (p *progress) show() {
	if p.live {
		p.sp.Set(p.title)
		if p.phase == "" && p.tail == nil {
			// The engine makes and starts the step's container first.
			p.sp.Output("starting its container")
		}
		return
	}
	ui.Sub(p.out, "%s", p.title)
}

// fail ends the current RUN step, showing the end of its output, and
// returns err in fewer words: imagebuilder's has the whole command.
func (p *progress) fail(err error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintln(p.log, "--> "+err.Error())
	msg := err.Error()
	if i := strings.LastIndex(msg, " failed with exit code "); strings.HasPrefix(msg, "running '") && i >= 0 {
		msg = "failed with exit code " + msg[i+len(" failed with exit code "):]
	}
	err = fmt.Errorf("build step %s %s", p.title, msg)
	if p.logPath != "" {
		err = fmt.Errorf("%w (whole output: %s)", err, p.logPath)
	}
	if p.verbose {
		// Its output is on the screen already.
		return err
	}
	show := func(w io.Writer) {
		ui.Warn(w, "%s failed after %s, its last lines:", p.title, ui.Dur(time.Since(p.started)))
		for _, l := range p.tail {
			fmt.Fprintln(w, "    "+ui.Dim(l))
		}
	}
	if p.live {
		// Not Stop: the spinner is the command's (ui.Task), not the build's.
		p.sp.Finish(show)
	} else {
		show(p.out)
	}
	return err
}

// line takes one line of output of a RUN step, from stdout or stderr.
func (p *progress) line(l string, stderr bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.dl.line(l); w != "" {
		p.warn(w)
	}
	if t, ok := strings.CutPrefix(l, plan.StepMarker); ok {
		// start took the title from the instruction already.
		if t = ui.Clean(t); t != p.title {
			p.title = t
			p.show()
		}
		if p.live {
			// Its container runs: until the step prints more.
			p.sp.Output("running")
		}
		return
	}
	if t, ok := strings.CutPrefix(l, plan.PhaseMarker); ok {
		p.phase, p.apt = ui.Clean(t), false
		if p.live {
			p.sp.Output(p.phase)
		} else if p.verbose {
			ui.Sub(p.out, "%s: %s", p.title, p.phase)
		}
		return
	}
	if s, ok := aptStatus(l); ok {
		p.apt = true
		if p.live {
			if r := p.dl.slow(); r != "" && strings.HasPrefix(l, "dlstatus:") {
				s += ", " + r
			}
			p.sp.Output(join(p.phase, s))
		}
		return
	}
	p.tail = append(p.tail, ui.Clean(l))
	if len(p.tail) > tailLines {
		p.tail = p.tail[len(p.tail)-tailLines:]
	}
	if p.live {
		// apt's own lines come between its status lines: they would
		// replace the percent.
		if c := ui.Clean(l); c != "" && !p.apt {
			p.sp.Output(join(p.phase, c))
		}
		return
	}
	if !p.verbose {
		return
	}
	if stderr {
		fmt.Fprintln(os.Stderr, l)
	} else {
		fmt.Println(l)
	}
}

// warn shows a warning of the step's that does not end it (dlMeter's),
// above the spinner's line.
func (p *progress) warn(msg string) {
	fmt.Fprintln(p.log, "--> warning: "+msg)
	if p.live {
		p.sp.Print(func(w io.Writer) { ui.Warn(w, "%s", msg) })
		return
	}
	ui.Warn(p.out, "%s", msg)
}

func join(phase, s string) string {
	if phase == "" {
		return s
	}
	return phase + ": " + s
}

// aptStatus reads a line of apt's status protocol (APT::Status-Fd):
// "dlstatus:<n>:<percent>:<text>" while downloading, "pmstatus:<package>:
// <percent>:<text>" while installing, as "34% <text>". The package may
// have an architecture (libc6:amd64), so the percent is the first number
// after it.
func aptStatus(l string) (string, bool) {
	rest, ok := strings.CutPrefix(l, "dlstatus:")
	if !ok {
		if rest, ok = strings.CutPrefix(l, "pmstatus:"); !ok {
			return "", false
		}
	}
	f := strings.Split(rest, ":")
	for i := 1; i < len(f); i++ {
		if pct, err := strconv.ParseFloat(f[i], 64); err == nil {
			return fmt.Sprintf("%.0f%% %s", pct, strings.Join(f[i+1:], ":")), true
		}
	}
	return "", false
}

// writer is the output stream of RUN steps (stdout or stderr): it logs what
// comes and hands progress whole lines; a "\r" also ends one.
func (p *progress) writer(stderr bool) *lineWriter {
	return &lineWriter{p: p, stderr: stderr}
}

type lineWriter struct {
	p      *progress
	stderr bool
	buf    []byte
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.p.mu.Lock()
	w.p.log.Write(b)
	w.p.mu.Unlock()
	w.buf = append(w.buf, b...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			return len(b), nil
		}
		l := string(w.buf[:i])
		w.buf = w.buf[i+1:]
		if l != "" {
			w.p.line(l, w.stderr)
		}
	}
}

// flush hands on a last line without a newline.
func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		l := string(w.buf)
		w.buf = nil
		w.p.line(l, w.stderr)
	}
}
