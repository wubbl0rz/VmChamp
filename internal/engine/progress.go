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

// progress shows a build: live, one spinner line with the step's title and
// its phase, apt status or last output line, and a failed step's tail; else a
// line per step, or verbose all output. Everything goes raw to log.
type progress struct {
	// out gets the lines shown without the spinner.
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

// newProgress shows the build on sp, the command's spinner, so one clock runs
// over the whole command; without sp, a line per step.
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

// logf is imagebuilder's LogFn; only verbose shows it.
func (p *progress) logf(f string, a ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	msg := fmt.Sprintf(f, a...)
	fmt.Fprintln(p.log, "--> "+msg)
	if p.verbose {
		ui.Sub(p.out, "%s", msg)
	}
}

// set shows a non-RUN stretch of the build, such as the commit.
func (p *progress) set(what string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live {
		p.sp.Set(what)
	}
}

// start begins a RUN step, titled by the StepMarker in its instruction, or the instruction.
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

// show puts the step on the spinner or a line. No "[2/7]": step times vary widely.
func (p *progress) show() {
	if p.live {
		p.sp.Set("building the image: " + p.title)
		if p.phase == "" && p.tail == nil {
			// Until the engine has the step's shell running in the build
			// container, one for all steps.
			p.sp.Output("starting")
		}
		return
	}
	ui.Sub(p.out, "%s", p.title)
}

// fail shows the step's tail and shortens err (imagebuilder's has the whole command).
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
		// Already on the screen.
		return err
	}
	show := func(w io.Writer) {
		ui.Warn(w, "%s failed after %s, its last lines:", p.title, ui.Dur(time.Since(p.started)))
		for _, l := range p.tail {
			fmt.Fprintln(w, "    "+ui.Dim(l))
		}
	}
	if p.live {
		// Not Stop: the spinner belongs to the command.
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
	if t, ok := strings.CutPrefix(l, plan.WarnMarker); ok {
		p.warn(ui.Clean(t))
		return
	}
	if t, ok := strings.CutPrefix(l, plan.StepMarker); ok {
		// Usually start already has this title.
		if t = ui.Clean(t); t != p.title {
			p.title = t
			p.show()
		}
		if p.live {
			// Shown until the step prints more.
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
		// Keep apt's percent over its interleaved plain lines.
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

// warn shows a non-fatal warning (dlMeter's) above the spinner.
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

// aptStatus turns an APT::Status-Fd line (dlstatus:/pmstatus:) into "34% <text>".
// The package may contain a colon (libc6:amd64): take the first number.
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

// writer logs RUN output and hands progress whole lines ("\r" ends one too).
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
