package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// logSource is one of the logs vmchamp keeps on the host for a project.
type logSource struct {
	name    string // also its option: --build
	about   string // for the option's help
	file    func(p *project.Project) (string, error)
	console bool // only of a backend with a console (hasConsole)
	// output: no file; the engine keeps the container's output, written by out.
	output bool
	out    func(ctx context.Context, w io.Writer, o engine.OutputOptions) error
	// rotates: older lines are in bridge.Old(file).
	rotates bool
	// builder: the backend vm builder's log, shared by all projects.
	builder bool
	// none says why a builder's log is missing (noLogYet).
	none string
}

// Why the builder's logs may not be there yet.
const (
	noBuilderYet   = "the builder of the backend vm, the VM " + engine.QBuilderName + ", starts when vmchamp makes a vm's disk"
	noBootstrapYet = "vmchamp bootstraps the builder of the backend vm at the first build of a vm's base, and again when its image is old"
)

// logSources are the project's logs, in the order the overview shows them.
var logSources = []logSource{
	{name: "build", about: "the last image build", file: (*project.Project).BuildLogFile},
	{name: "bridge", about: "host requests and network refusals",
		file: (*project.Project).BridgeLogFile, rotates: true},
	{name: "console", about: "the machine's console (vm) or output (container)", console: true, rotates: true},
	{name: "builder", about: "the vm builder's console",
		file: builderFile(engine.BuilderConsoleLog), rotates: true, builder: true, none: noBuilderYet},
	{name: "builder-net", about: "the vm builder's network helper",
		file: builderFile(engine.BuilderNetLog), builder: true, none: noBuilderYet},
	{name: "bootstrap", about: "the last builder bootstrap",
		file: builderFile(engine.BootstrapLog), builder: true, none: noBootstrapYet},
	{name: "bootstrap-net", about: "the last bootstrap's network helper",
		file: builderFile(engine.BootstrapNetLog), builder: true, none: noBootstrapYet},
}

func builderFile(path func() (string, error)) func(*project.Project) (string, error) {
	return func(*project.Project) (string, error) { return path() }
}

// buildsDisks tells whether the builder makes the disk for backend ("": unknown).
func buildsDisks(backend string) bool {
	return backend == "" || engine.CapsOf(backend).Artifact == engine.ArtifactDisk
}

func onlyBuilder(sources []logSource) bool {
	return !slices.ContainsFunc(sources, func(s logSource) bool { return !s.builder })
}

// askedOf filters picked like sourcesOf, but keeps builder logs for any backend.
func askedOf(backend string, picked []logSource) []logSource {
	var out []logSource
	for _, s := range picked {
		if s.builder {
			out = append(out, s)
		} else {
			out = append(out, sourcesOf(backend, []logSource{s})...)
		}
	}
	return out
}

// consoleFile holds the current boot only: consoled restarts it and drops
// its rotated part at each boot.
func consoleFile(backend string) func(*project.Project) (string, error) {
	return func(p *project.Project) (string, error) { return engine.ConsoleLog(backend, p.VM()) }
}

func hasConsole(c engine.Caps) bool { return c.Console || c.Output }

// sourcesOf filters sources to those a machine of backend has. For an
// unknown backend ("") it lists the console log of every backend with one.
func sourcesOf(backend string, sources []logSource) []logSource {
	output := engine.CapsOf(backend).Output
	consoles := []string{backend}
	if backend == "" {
		consoles = engine.BackendsWith(func(c engine.Caps) bool { return c.Console })
	} else if !engine.CapsOf(backend).Console {
		consoles = nil
	}
	var out []logSource
	for _, s := range sources {
		if s.builder {
			if buildsDisks(backend) {
				out = append(out, s)
			}
			continue
		}
		if !s.console {
			out = append(out, s)
			continue
		}
		if output {
			s.file, s.output, s.rotates = nil, true, false
			out = append(out, s)
			continue
		}
		for _, b := range consoles {
			s.file = consoleFile(b)
			out = append(out, s)
		}
	}
	return out
}

// Stubbed by tests.
var (
	logsMachine = ownVM
	logsOutput  = engine.Output
)

// logsBackend returns p's machine (nil if none) and its backend. Without a
// machine it falls back to the saved settings: after setup changes the
// backend, the old machine's logs still belong to the old backend.
func logsBackend(ctx context.Context, p *project.Project) (*engine.Machine, string) {
	if m, err := logsMachine(ctx, p, io.Discard); err == nil && m != nil {
		return m, m.Backend
	}
	return nil, savedBackend(p)
}

func withOutput(p *project.Project, m *engine.Machine, sources []logSource) []logSource {
	out := slices.Clone(sources)
	for i := range out {
		if out[i].output {
			out[i].out = outputOf(p, m)
		}
	}
	return out
}

// outputOf writes the output of m. Without m it returns engine.ErrNoOutput,
// except when following: then it looks for the machine on each call.
func outputOf(p *project.Project, m *engine.Machine) func(context.Context, io.Writer, engine.OutputOptions) error {
	return func(ctx context.Context, w io.Writer, o engine.OutputOptions) error {
		if m == nil && !o.Follow {
			return engine.ErrNoOutput
		}
		if m == nil {
			found, err := logsMachine(ctx, p, io.Discard)
			if err != nil {
				return err
			}
			if found == nil || !found.Caps().Output {
				return engine.ErrNoOutput
			}
			m = found
		}
		return logsOutput(ctx, m, w, o)
	}
}

func (s logSource) writeOutput(ctx context.Context, w io.Writer, o engine.OutputOptions) error {
	if s.out == nil {
		return engine.ErrNoOutput
	}
	return s.out(ctx, w, o)
}

func outputAbout(p *project.Project) string {
	return "the output of the container " + p.VM()
}

// outputCommand is the engine command that shows the container's output.
func outputCommand(p *project.Project, m *engine.Machine) string {
	cli := engine.KindDocker
	if m != nil && engine.KindOf(m.Engine) == engine.KindPodman {
		cli = engine.KindPodman
	}
	return cli + " logs " + p.VM()
}

// checkSources fails for the first picked source p's backend lacks.
func checkSources(p *project.Project, backend string, picked []logSource) error {
	has := sourcesOf(backend, picked)
	for _, s := range picked {
		if !s.builder && !slices.ContainsFunc(has, func(h logSource) bool { return h.name == s.name }) {
			return fmt.Errorf("%s is on the backend %s: only machines of the backend %s have a %s log", p.Name, backend,
				strings.Join(engine.BackendsWith(hasConsole), " or "), s.name)
		}
	}
	return nil
}

// logsLineMax caps overview lines (a build step can be KBs).
const (
	logsTail    = 20
	logsLineMax = 300
)

var logsPoll = 250 * time.Millisecond

// logsMachinePoll is slower than logsPoll: the check lists vm machines and
// asks the container engine.
var logsMachinePoll = 2 * time.Second

// logsOpts are the options of logs.
type logsOpts struct {
	sources                map[string]*bool // one per logSources
	follow, path, raw, all *bool
	machines               *machineList
}

func logsFlags() (*flag.FlagSet, *logsOpts) {
	fl := newFlags("logs")
	o := &logsOpts{sources: map[string]*bool{}}
	o.machines = machinesFlag(fl)
	for _, s := range logSources {
		o.sources[s.name] = fl.Bool(s.name, false, "show "+s.about)
	}
	o.follow = fl.Bool("follow", false, "keep printing new lines")
	o.all = fl.Bool("all", false, "every machine; with --follow the running ones")
	o.path = fl.Bool("path", false, "print the log paths only")
	o.raw = fl.Bool("raw", false, "print the log unchanged, with escape codes")
	return fl, o
}

// logs shows an overview of the project's logs, or the requested ones in
// full; of several machines (-m more than once, --all) one after another,
// or with --follow interleaved.
func logs(ctx context.Context, args []string) error {
	fl, o := logsFlags()
	// -f is short for --follow, as in tail and journalctl.
	args = append([]string(nil), args...)
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "-f" {
			args[i] = "--follow"
		}
	}
	noArgs(ctx, fl.Name(), parseInterspersed(fl, args))
	follow, path, raw := *o.follow, *o.path, *o.raw
	var picked []logSource
	for _, s := range logSources {
		if *o.sources[s.name] {
			picked = append(picked, s)
		}
	}
	if path && follow {
		commandError("logs", "--path and --follow do not go together")
	}
	if raw && (path || follow || len(picked) == 0) {
		commandError("logs", "--raw goes with a log asked for (%s), not with --path or --follow", logOptions())
	}
	if *o.all && len(*o.machines) > 0 {
		commandError("logs", "--all and -m do not go together: --all is every machine")
	}
	if *o.all || len(*o.machines) > 1 {
		switch {
		case path:
			commandError("logs", "--path takes one machine: its paths are for a script, without machine names")
		case raw:
			commandError("logs", "--raw takes one machine: it prints the log unchanged, without machine names")
		}
		ts, err := logsTargets(ctx, *o.machines, *o.all, follow, picked)
		if err != nil {
			return err
		}
		if len(ts) == 0 {
			fmt.Println(noMachines(follow))
			return nil
		}
		if follow {
			gs, err := followGroups(ts)
			if err != nil {
				return err
			}
			return followMachines(ctx, os.Stdout, os.Stderr, gs)
		}
		return showMachines(ctx, os.Stdout, ts, len(picked) > 0)
	}
	p, err := target(ctx, strings.Join(*o.machines, ""))
	if err != nil {
		return err
	}
	engine.SetLockOwner(fl.Name() + " " + p.Name)
	m, backend := logsBackend(ctx, p)
	if err := checkSources(p, backend, picked); err != nil {
		return err
	}
	picked = withOutput(p, m, askedOf(backend, picked))
	has := withOutput(p, m, sourcesOf(backend, logSources))
	if follow {
		if len(picked) == 0 {
			picked = has
		}
		there := machineThere(p, backend, installedMachines)
		if onlyBuilder(picked) {
			// Not the project's: they go on without its machine.
			there = nil
		}
		files, err := followFiles(p, picked)
		if err != nil {
			return err
		}
		return followLogs(ctx, os.Stdout, os.Stderr, files, there)
	}
	if len(picked) == 0 {
		if path {
			return printLogPaths(os.Stdout, os.Stderr, p, m, has)
		}
		return logsOverview(ctx, os.Stdout, p, has)
	}
	if path {
		return printLogPaths(os.Stdout, os.Stderr, p, m, picked)
	}
	return pageLogs(ctx, p, picked, raw)
}

// followFiles are the logs of sources of p to follow.
func followFiles(p *project.Project, sources []logSource) ([]logFile, error) {
	var files []logFile
	for _, s := range sources {
		if s.output {
			files = append(files, logFile{name: s.name, out: s.writeOutput})
			continue
		}
		file, err := s.file(p)
		if err != nil {
			return nil, err
		}
		files = append(files, logFile{name: s.name, path: file, rotates: s.rotates, builder: s.builder})
	}
	return files, nil
}

func logOptions() string {
	var o []string
	for _, s := range logSources {
		o = append(o, "--"+s.name)
	}
	return strings.Join(o[:len(o)-1], ", ") + " or " + o[len(o)-1]
}

func noLogYet(p *project.Project, s logSource) error {
	if s.builder {
		return fmt.Errorf("no %s log yet: %s", s.name, s.none)
	}
	if s.output {
		return fmt.Errorf("%s has no %s yet: its container %s is not there", p.Name, s.name, p.VM())
	}
	return fmt.Errorf("%s has no %s log yet", p.Name, s.name)
}

// printLogPaths prints each source's path, existing or not. An output source
// has no file: stderr names the engine command instead, and asked for alone
// it is an error so `less $(...)` gets no empty path.
func printLogPaths(w, stderr io.Writer, p *project.Project, m *engine.Machine, sources []logSource) error {
	if !slices.ContainsFunc(sources, func(s logSource) bool { return !s.output }) && len(sources) > 0 {
		return fmt.Errorf("%s's %s is no file: its container's output, which its engine keeps (%s, %s)",
			p.Name, sources[0].name, logsCommand(p, sources[0].name), ui.Cyan(outputCommand(p, m)))
	}
	for _, s := range sources {
		if s.output {
			fmt.Fprintln(stderr, ui.Dim(s.name+": no file, the container's output: ")+ui.Cyan(outputCommand(p, m)))
			continue
		}
		file, err := s.file(p)
		if err != nil {
			return err
		}
		for _, part := range logParts(file, s.rotates) {
			fmt.Fprintln(w, part)
		}
	}
	return nil
}

// logParts are the files of the log at path, oldest (rotated) first.
func logParts(path string, rotates bool) []string {
	if rotates {
		if _, err := os.Stat(bridge.Old(path)); err == nil {
			return []string{bridge.Old(path), path}
		}
	}
	return []string{path}
}

// tailParts reads earlier parts when the last one has fewer than n lines.
func tailParts(parts []string, n int) (lines []string, more bool, err error) {
	for i := len(parts) - 1; i >= 0; i-- {
		l, m, err := tailLines(parts[i], n-len(lines))
		if err != nil {
			if i < len(parts)-1 && errors.Is(err, fs.ErrNotExist) {
				// The rotated part was removed in between.
				return lines, false, nil
			}
			return nil, false, err
		}
		lines = append(l, lines...)
		if m || len(lines) >= n {
			return lines, m || i > 0, nil
		}
	}
	return lines, false, nil
}

func logsOverview(ctx context.Context, w io.Writer, p *project.Project, sources []logSource) error {
	for i, s := range sources {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if s.output {
			lines, more, err := outputTail(ctx, s, logsTail)
			switch {
			case errors.Is(err, engine.ErrNoOutput):
				fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim("none yet"))
				continue
			case err != nil:
				// Engine error: still show the other logs.
				fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim(err.Error()))
				continue
			}
			fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim(outputAbout(p)))
			writeTail(w, p, s, lines, more)
			continue
		}
		file, err := s.file(p)
		if err != nil {
			return err
		}
		fi, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim("none yet"))
			continue
		} else if err != nil {
			return err
		}
		fmt.Fprintf(w, "%s  %s  %s\n", ui.Bold(s.name), ui.Ago(fi.ModTime()), ui.Dim(file))
		lines, more, err := tailParts(logParts(file, s.rotates), logsTail)
		if err != nil {
			return err
		}
		writeTail(w, p, s, lines, more)
	}
	return nil
}

func writeTail(w io.Writer, p *project.Project, s logSource, lines []string, more bool) {
	if len(lines) == 0 {
		fmt.Fprintln(w, "  "+ui.Dim("(empty)"))
		return
	}
	if more {
		fmt.Fprintln(w, "  "+ui.Dim(fmt.Sprintf("... the whole log: %s", logsCommand(p, s.name))))
	}
	for _, l := range lines {
		fmt.Fprintln(w, "  "+shortLine(ui.Plain(l), logsLineMax))
	}
}

func outputTail(ctx context.Context, s logSource, n int) (lines []string, more bool, err error) {
	var b bytes.Buffer
	if err := s.writeOutput(ctx, &b, engine.OutputOptions{Tail: n + 1}); err != nil {
		return nil, false, err
	}
	lines = logLines(b.Bytes())
	if len(lines) > n {
		return lines[len(lines)-n:], true, nil
	}
	return lines, false, nil
}

// logLines splits on "\r" too (progress bars) and drops empty lines.
func logLines(b []byte) (lines []string) {
	for _, l := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func tailLines(path string, n int) (lines []string, more bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	// A build log can be long: only its end counts.
	const window = 256 << 10
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	start := max(fi.Size()-window, 0)
	b := make([]byte, fi.Size()-start)
	if _, err := f.ReadAt(b, start); err != nil && err != io.EOF {
		return nil, false, err
	}
	if start > 0 {
		// The first line is cut off.
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	lines = logLines(b)
	if len(lines) > n {
		return lines[len(lines)-n:], true, nil
	}
	return lines, start > 0, nil
}

// shortLine cuts l after limit characters, noting how much was cut.
func shortLine(l string, limit int) string {
	n := 0
	for i := range l {
		if n == limit {
			return l[:i] + ui.Dim(fmt.Sprintf(" … %s more", ui.Bytes(int64(len(l)-i))))
		}
		n++
	}
	return l
}

// pageLogs shows sources in full, through the pager on a terminal. Escape
// sequences written by the machine are stripped unless raw, also into pipes,
// as `vmchamp logs --console | less -R` reaches a terminal too. Output
// sources are read before the pager starts, so a missing one is an error.
func pageLogs(ctx context.Context, p *project.Project, sources []logSource, raw bool) error {
	l, err := loadLogs(ctx, p, sources, len(sources) == 1)
	if err != nil {
		return err
	}
	return withPager(ctx, raw, func(w io.Writer, head func(string)) error {
		return l.write(w, head, len(sources) > 1)
	})
}

// withPager runs write with the pager's stdin (pager), through a
// plainWriter unless raw. head writes a heading of vmchamp's own, with its
// colours: past the plainWriter, after what it holds.
func withPager(ctx context.Context, raw bool, write func(w io.Writer, head func(string)) error) error {
	pw, done, err := pager(ctx)
	if err != nil {
		return err
	}
	w := pw
	head := func(s string) { fmt.Fprintln(pw, s) }
	if !raw {
		// Strip the machine's escape sequences whatever $PAGER or $LESS allow.
		lw, pdone := &plainWriter{w: pw}, done
		w, done = lw, func() error { lw.Flush(); return pdone() }
		head = func(s string) { lw.Flush(); fmt.Fprintln(pw, s) }
	}
	if err := write(w, head); err != nil && !isPipeClosed(err) {
		done()
		return err
	}
	return done()
}

// loadedLogs are the logs of p to page: each source's file, or its output
// read already.
type loadedLogs struct {
	p       *project.Project
	sources []logSource
	files   []string
	outputs map[int]*bytes.Buffer
}

// loadLogs reads p's output sources and finds its files; strict: one not
// there yet is an error (noLogYet), else "none yet" in the text.
func loadLogs(ctx context.Context, p *project.Project, sources []logSource, strict bool) (*loadedLogs, error) {
	l := &loadedLogs{p: p, sources: sources, outputs: map[int]*bytes.Buffer{}}
	for i, s := range sources {
		if s.output {
			var b bytes.Buffer
			err := s.writeOutput(ctx, &b, engine.OutputOptions{})
			switch {
			case errors.Is(err, engine.ErrNoOutput):
				if strict {
					return nil, noLogYet(p, s)
				}
			case err != nil:
				return nil, err
			default:
				l.outputs[i] = &b
			}
			l.files = append(l.files, "")
			continue
		}
		file, err := s.file(p)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			if strict {
				return nil, noLogYet(p, s)
			}
		} else if err != nil {
			return nil, err
		}
		l.files = append(l.files, file)
	}
	return l, nil
}

// write writes the logs to w; headings: each after a heading (head) of its
// name and path, a blank line between them.
func (l *loadedLogs) write(w io.Writer, head func(string), headings bool) error {
	for i, s := range l.sources {
		if headings {
			if i > 0 {
				fmt.Fprintln(w)
			}
			about := l.files[i]
			if s.output {
				about = outputAbout(l.p)
			}
			head(fmt.Sprintf("%s  %s", ui.Bold(s.name), ui.Dim(about)))
		}
		if s.output {
			b := l.outputs[i]
			if b == nil {
				fmt.Fprintln(w, ui.Dim("none yet"))
				continue
			}
			if _, err := w.Write(b.Bytes()); err != nil {
				return err
			}
			continue
		}
		if _, err := os.Stat(l.files[i]); errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(w, ui.Dim("none yet"))
			continue
		}
		if err := copyParts(w, logParts(l.files[i], s.rotates)); err != nil {
			return err
		}
	}
	return nil
}

// copyParts skips a rotated part that was removed in between.
func copyParts(w io.Writer, parts []string) error {
	for i, part := range parts {
		f, err := os.Open(part)
		if err != nil {
			if i < len(parts)-1 && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return err
		}
		_, err = io.Copy(w, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// pager returns $PAGER's (else less's) stdin when stdout is a terminal, else
// stdout. done waits for the pager.
func pager(ctx context.Context) (w io.Writer, done func() error, err error) {
	pg, _ := pagerCommand()
	if !stdoutTerminal() || pg == "" {
		return os.Stdout, func() error { return nil }, nil
	}
	return startPager(ctx, pg)
}

// pagerCommand returns "" if there is no pager; isLess because less takes +Ng.
func pagerCommand() (pg string, isLess bool) {
	pg = os.Getenv("PAGER")
	if pg == "" {
		if _, err := exec.LookPath("less"); err != nil {
			return "", false
		}
		pg = "less"
	}
	f := strings.Fields(pg)
	return pg, len(f) > 0 && filepath.Base(f[0]) == "less"
}

// startPager falls back to stdout if pg does not start.
func startPager(ctx context.Context, pg string) (w io.Writer, done func() error, err error) {
	nop := func() error { return nil }
	// Through sh, like git does: $PAGER may carry arguments.
	cmd := exec.CommandContext(ctx, "sh", "-c", pg)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// As git does: quit if it fits, keep colors and the screen.
	cmd.Env = os.Environ()
	if os.Getenv("LESS") == "" {
		cmd.Env = append(cmd.Env, "LESS=FRX")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return os.Stdout, nop, nil
	}
	return in, func() error {
		in.Close()
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			var xe *exec.ExitError
			if !errors.As(err, &xe) {
				return err
			}
		}
		return nil
	}, nil
}

func isPipeClosed(err error) bool {
	return errors.Is(err, os.ErrClosed) || errors.Is(err, fs.ErrClosed) || strings.Contains(err.Error(), "broken pipe")
}

// logFile is a log to follow: a file, or with out a machine's output.
type logFile struct {
	name, path string
	rotates    bool
	builder    bool // the builder's: the same file for every machine
	out        func(ctx context.Context, w io.Writer, o engine.OutputOptions) error
}

// logLabel prefixes followed lines, padded so they stay aligned.
func logLabel(name string) string {
	return ui.Dim(fmt.Sprintf("%-*s │", logNameWidth(), name)) + " "
}

func logNameWidth() int {
	wd := 0
	for _, s := range logSources {
		wd = max(wd, len(s.name))
	}
	return wd
}

// machineLister lists the machines as installedMachines does.
type machineLister func(ctx context.Context) (ms []engine.Machine, err, cerr error)

// machineThere reports whether p's machine exists on either backend. A
// backend that failed to answer is an error, not a removed machine; the host
// engine's error counts only for a host-engine backend, so an unreachable
// docker does not stop following a VM's logs.
func machineThere(p *project.Project, backend string, list machineLister) func(ctx context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		ms, err, cerr := list(ctx)
		if slices.ContainsFunc(ms, func(m engine.Machine) bool { return m.Name == p.VM() && takenBy(p, &m) == "" }) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !engine.CapsOf(backend).HostEngine {
			return false, nil
		}
		return false, cerr
	}
}

// logGroup is the logs of one machine to follow.
type logGroup struct {
	// prefix goes before each line's label: the machine's name column
	// (machineColumn), "" for one machine.
	prefix string
	files  []logFile
	// there, if set, tells whether the machine is there (machineThere);
	// nil: the logs do not end with a machine (the builder's).
	there func(context.Context) (bool, error)
}

// followLogs follows the logs of one machine: followMachines without a
// name column.
func followLogs(ctx context.Context, w, stderr io.Writer, files []logFile, there func(context.Context) (bool, error)) error {
	return followMachines(ctx, w, stderr, []logGroup{{files: files, there: there}})
}

// followMachines works like tail -F: it prints the last logsTail lines of
// each file, then new lines until ctx is done. A missing or recreated file
// is read from its start; at a rotation the old file's rest comes first. One
// loop reads all files of all groups, so lines of two logs never mix; a
// partial line waits until its file stays quiet for a poll.
//
// A group's there, if set, is asked every logsMachinePoll and when one of
// its logs vanishes. Once the machine was seen and is gone, its logs are
// printed to their end and left; when no group with a there is left,
// followMachines returns nil. Errors from there count as "not seen".
//
// Outputs (logFile.out) are followed concurrently by followOutput, through
// lockedWriter so lines stay whole.
func followMachines(ctx context.Context, w, stderr io.Writer, groups []logGroup) error {
	outputs := false
	for _, g := range groups {
		outputs = outputs || slices.ContainsFunc(g.files, func(f logFile) bool { return f.out != nil })
	}
	cancels := make([]context.CancelFunc, len(groups))
	if outputs {
		w, stderr = &lockedWriter{w: w}, &lockedWriter{w: stderr}
		var wg sync.WaitGroup
		defer func() {
			for _, c := range cancels {
				if c != nil {
					c()
				}
			}
			wg.Wait()
		}()
		for gi, g := range groups {
			// Its own, to end its outputs when its machine is removed.
			gctx, cancel := context.WithCancel(ctx)
			cancels[gi] = cancel
			for _, f := range g.files {
				if f.out == nil {
					continue
				}
				label := g.prefix + logLabel(f.name)
				wg.Go(func() { followOutput(gctx, w, stderr, f, label) })
			}
		}
	}
	type tail struct {
		logFile
		group   int
		label   string
		out     *plainWriter
		off     int64
		seen    bool        // the file was there at the last look
		waiting bool        // its "no log yet" was said
		last    os.FileInfo // the file read at the last look, nil if none
	}
	var tails []*tail
	for gi, g := range groups {
		for _, f := range g.files {
			if f.out != nil {
				continue
			}
			off, err := tailOffset(f.path, logsTail)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			label := g.prefix + logLabel(f.name)
			t := &tail{logFile: f, group: gi, label: label, out: &plainWriter{w: w, label: label}, off: off, seen: err == nil}
			tails = append(tails, t)
			if err == nil && f.rotates {
				// Few lines since the last rotation: start in the rotated part.
				if lines, more, err := tailLines(f.path, logsTail); err == nil && !more && len(lines) < logsTail {
					old := bridge.Old(f.path)
					if o, err := tailOffset(old, logsTail-len(lines)); err == nil {
						if _, err := copyFrom(t.out, old, o); err != nil {
							return err
						}
						t.out.Flush()
					}
				}
			}
		}
	}
	// read reports, per group, whether a file that was there went away.
	read := func() (vanished []bool, err error) {
		vanished = make([]bool, len(groups))
		for _, t := range tails {
			fi, err := os.Stat(t.path)
			grew := false
			if t.last != nil && (errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(fi, t.last)) {
				// Rotated, removed or recreated.
				rotated := false
				if t.rotates {
					old := bridge.Old(t.path)
					if ofi, err := os.Stat(old); err == nil && os.SameFile(ofi, t.last) {
						// The rest written before it rotated.
						n, err := copyFrom(t.out, old, t.off)
						if err != nil {
							return vanished, err
						}
						grew, rotated = n > 0, true
						t.out.Flush()
					}
				}
				t.last, t.off = nil, 0
				if rotated && err != nil {
					// The new file is coming: neither "no log yet" nor vanished.
					t.seen, t.waiting = false, true
					continue
				}
			}
			switch {
			case errors.Is(err, fs.ErrNotExist):
				vanished[t.group] = vanished[t.group] || t.seen
				t.seen = false
				t.off = 0
			case err != nil:
				return vanished, err
			default:
				t.seen, t.waiting, t.last = true, false, fi
				if fi.Size() < t.off {
					t.out.Flush()
					t.off = 0
				}
				if fi.Size() > t.off {
					n, err := copyFrom(t.out, t.path, t.off)
					t.off += n
					if err != nil {
						return vanished, err
					}
					grew = n > 0
				}
			}
			if !grew {
				t.out.Flush()
			}
		}
		return vanished, nil
	}
	flush := func() {
		for _, t := range tails {
			t.out.Flush()
		}
	}
	seen := make([]bool, len(groups)) // the group's machine was seen
	ending := 0                       // groups that end with their machine
	var asked time.Time
	for gi, g := range groups {
		if g.there != nil {
			ending++
			seen[gi], _ = g.there(ctx)
			asked = time.Now()
		}
	}
	for {
		vanished, err := read()
		if err != nil {
			return err
		}
		poll := time.Since(asked) >= logsMachinePoll
		for gi, g := range groups {
			if g.there == nil || !poll && !vanished[gi] {
				continue
			}
			ok, err := g.there(ctx)
			asked = time.Now()
			switch {
			case err != nil || ctx.Err() != nil:
				// No answer: the machine may still be there.
			case ok:
				seen[gi] = true
			case seen[gi]:
				// What it wrote up to its end, then its logs are left.
				if _, err := read(); err != nil {
					return err
				}
				tails = slices.DeleteFunc(tails, func(t *tail) bool {
					if t.group == gi {
						t.out.Flush()
					}
					return t.group == gi
				})
				if cancels[gi] != nil {
					cancels[gi]()
				}
				groups[gi].there = nil
				ending--
				msg := "machine removed"
				if ending == 0 {
					msg += ", stopping"
				}
				fmt.Fprintln(stderr, g.prefix+ui.Dim(msg))
				if ending == 0 {
					flush()
					return nil
				}
			}
		}
		for _, t := range tails {
			if !t.seen && !t.waiting {
				fmt.Fprintln(stderr, t.label+ui.Dim("no log yet, waiting for it"))
				t.waiting = true
			}
		}
		select {
		case <-ctx.Done():
			flush()
			return nil
		case <-time.After(logsPoll):
		}
	}
}

// followOutput follows f's output like followMachines a file, each line
// after label. When the machine stops or is missing, it retries every
// logsMachinePoll from the last line's time (stampWriter), so a restarted
// machine's boot shows. Each reason for no output goes to stderr once.
func followOutput(ctx context.Context, w, stderr io.Writer, f logFile, label string) {
	pw := &plainWriter{w: w, label: label}
	sw := &stampWriter{w: pw}
	o := engine.OutputOptions{Tail: logsTail, Follow: true, Timestamps: true}
	said := ""
	for {
		err := f.out(ctx, sw, o)
		sw.Flush()
		pw.Flush()
		if ctx.Err() != nil {
			return
		}
		why := ""
		switch {
		case errors.Is(err, engine.ErrNoOutput):
			why = "no output yet, waiting for its container"
		case err != nil:
			why = err.Error() + ", trying again"
		}
		if why != "" && why != said {
			fmt.Fprintln(stderr, label+ui.Dim(why))
		}
		said = why
		o = engine.OutputOptions{Follow: true, Timestamps: true, Since: sw.last}
		if sw.last.IsZero() && sw.wrote {
			// Lines without a timestamp: continue from now.
			o.Since = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(logsMachinePoll):
		}
	}
}

// stampWriter strips the leading timestamp (OutputOptions.Timestamps) from
// each line and drops lines not after the last one, since re-asking from that
// second makes the engine send them again.
type stampWriter struct {
	w     io.Writer
	buf   []byte
	last  time.Time
	wrote bool
}

func (s *stampWriter) Write(b []byte) (int, error) {
	s.buf = append(s.buf, b...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		line := s.buf[:i+1]
		s.buf = s.buf[i+1:]
		if err := s.line(line); err != nil {
			return len(b), err
		}
	}
}

func (s *stampWriter) line(l []byte) error {
	if stamp, rest, ok := bytes.Cut(l, []byte(" ")); ok {
		if t, err := time.Parse(time.RFC3339Nano, string(stamp)); err == nil {
			if !t.After(s.last) {
				return nil
			}
			s.last, l = t, rest
		}
	}
	s.wrote = true
	_, err := s.w.Write(l)
	return err
}

func (s *stampWriter) Flush() {
	if len(s.buf) > 0 {
		s.line(s.buf)
		s.buf = nil
	}
}

// lockedWriter serializes Writes so lines from several goroutines don't mix.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// tailOffset returns where the last n lines of the file begin, looking at
// its end only.
func tailOffset(path string, n int) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	const window = 256 << 10
	start := max(fi.Size()-window, 0)
	b := make([]byte, fi.Size()-start)
	if _, err := f.ReadAt(b, start); err != nil && err != io.EOF {
		return 0, err
	}
	end := len(b)
	if end > 0 && b[end-1] == '\n' {
		end-- // the last line's end
	}
	for range n {
		i := bytes.LastIndexByte(b[:end], '\n')
		if i < 0 {
			if start > 0 {
				// The window's first line is partial: start after it.
				if j := bytes.IndexByte(b, '\n'); j >= 0 {
					return start + int64(j) + 1, nil
				}
			}
			return start, nil
		}
		end = i
	}
	return start + int64(end) + 1, nil
}

func copyFrom(w io.Writer, path string, off int64) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.Copy(w, bufio.NewReader(f))
}

// logsCommand is the command that shows p's log source in full; it names the
// project unless it is the current directory's.
func logsCommand(p *project.Project, source string) string {
	c := "vmchamp logs --" + source
	if !slices.ContainsFunc(logSources, func(s logSource) bool { return s.name == source && s.builder }) && otherProject(p) != "" {
		c += projectOpt(p)
	}
	return ui.Cyan(c)
}

func stdoutTerminal() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// lineMax bounds a held-back line: the machine's may never end.
const lineMax = 4 << 10

// plainWriter writes lines to w after label, cleaned with ui.Plain. "\r"
// ends a line too (progress bars); "\r\n" and "\r\r\n" count as one end.
type plainWriter struct {
	w      io.Writer
	label  string // goes before each line
	buf    []byte
	lastCR bool // the last line ended in "\r": a "\r" or "\n" right after ends no line
}

func (p *plainWriter) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexAny(p.buf, "\r\n")
		if i < 0 {
			if len(p.buf) > lineMax { // a machine's line without end
				p.Flush()
			}
			return len(b), nil
		}
		line, end := p.buf[:i], p.buf[i]
		p.buf = p.buf[i+1:]
		if i == 0 && p.lastCR { // "\r\n", "\r\r\n": one line end
			p.lastCR = end == '\r'
			continue
		}
		p.lastCR = end == '\r'
		if _, err := fmt.Fprintln(p.w, p.label+ui.Plain(string(line))); err != nil {
			return len(b), err
		}
	}
}

func (p *plainWriter) Flush() {
	if len(p.buf) > 0 {
		fmt.Fprintln(p.w, p.label+ui.Plain(string(p.buf)))
		p.buf = nil
	}
}
