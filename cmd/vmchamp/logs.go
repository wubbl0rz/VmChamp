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
	// output: the console of a backend with Caps.Output: no file but the
	// machine's output its engine keeps, which out writes (outputOf).
	output bool
	out    func(ctx context.Context, w io.Writer, o engine.OutputOptions) error
	// rotates: the log, cut at a size, has its older part in
	// bridge.Old(file) (the bridge's and the console's).
	rotates bool
	// builder: the log is the builder's (backend vm), one for all
	// projects: listed for a project whose backend builds disks
	// (Caps.Artifact), asked for of any.
	builder bool
	// none says why a builder's log is not there yet (noLogYet).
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

// builderFile is a log source's file of one of the builder's logs
// (engine.BuilderConsoleLog and the like): the same for each project.
func builderFile(path func() (string, error)) func(*project.Project) (string, error) {
	return func(*project.Project) (string, error) { return path() }
}

// buildsDisks tells whether a machine of backend ("": not known) has its
// disk made by the builder: then the builder's logs are its too.
func buildsDisks(backend string) bool {
	return backend == "" || engine.CapsOf(backend).Artifact == engine.ArtifactDisk
}

// onlyBuilder tells whether all of sources are the builder's: they do not
// end with the project's machine.
func onlyBuilder(sources []logSource) bool {
	return !slices.ContainsFunc(sources, func(s logSource) bool { return !s.builder })
}

// askedOf are the sources asked for, of a machine of backend: as
// sourcesOf, but the builder's of any backend (checkSources let them).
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

// consoleFile is the console log of p's machine of backend
// (engine.ConsoleLog). It holds the current boot only: consoled starts
// it anew and removes its rotated part at each boot, so a rotated part
// there is of the same boot, its start.
func consoleFile(backend string) func(*project.Project) (string, error) {
	return func(p *project.Project) (string, error) { return engine.ConsoleLog(backend, p.VM()) }
}

// hasConsole tells whether a backend's machines have a console: a log
// file (Caps.Console: a vm's serial console) or their output its engine
// keeps (Caps.Output: a container's).
func hasConsole(c engine.Caps) bool { return c.Console || c.Output }

// sourcesOf are those of sources a machine of backend has, for it: the
// console only with hasConsole, the backend's (with Caps.Output its
// output, without a file: out, set by withOutput); the builder's only
// with buildsDisks. Of backend "" (not known: no machine, no settings)
// the console log of each backend that has one.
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

// logsMachine finds p's machine for logs; logsOutput writes a machine's
// output (engine.Output). The tests stub them.
var (
	logsMachine = ownVM
	logsOutput  = engine.Output
)

// logsBackend is p's machine (nil: none, or it cannot be found) and its
// backend, the one its saved settings name only without a machine: after
// setup changed the backend, the machine there until the next start is
// still of the old one, and its logs are its backend's.
func logsBackend(ctx context.Context, p *project.Project) (*engine.Machine, string) {
	if m, err := logsMachine(ctx, p, io.Discard); err == nil && m != nil {
		return m, m.Backend
	}
	return nil, savedBackend(p)
}

// withOutput are sources with the out of each output source set to write
// the output of p's machine m (outputOf).
func withOutput(p *project.Project, m *engine.Machine, sources []logSource) []logSource {
	out := slices.Clone(sources)
	for i := range out {
		if out[i].output {
			out[i].out = outputOf(p, m)
		}
	}
	return out
}

// outputOf writes the output of p's machine m (logsOutput); without m
// (none yet): engine.ErrNoOutput, but following it looks for it at each
// call, as --follow waits for one.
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

// writeOutput writes the output of s, an output source (out); without
// out (no machine bound: withOutput) engine.ErrNoOutput.
func (s logSource) writeOutput(ctx context.Context, w io.Writer, o engine.OutputOptions) error {
	if s.out == nil {
		return engine.ErrNoOutput
	}
	return s.out(ctx, w, o)
}

// outputAbout says where the output source of p is from, in place of
// its path.
func outputAbout(p *project.Project) string {
	return "the output of the container " + p.VM()
}

// outputCommand is the engine's command that shows the output of p's
// container m (nil: not known), for --path.
func outputCommand(p *project.Project, m *engine.Machine) string {
	cli := engine.KindDocker
	if m != nil && engine.KindOf(m.Engine) == engine.KindPodman {
		cli = engine.KindPodman
	}
	return cli + " logs " + p.VM()
}

// checkSources fails for the first of picked that p, on backend, lacks.
// The builder's are there for any.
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

// logsTail is how many of the last lines of each log the overview shows;
// logsLineMax how many characters of each (a build step can be KBs).
const (
	logsTail    = 20
	logsLineMax = 300
)

// logsPoll is how often --follow looks for new lines.
var logsPoll = 250 * time.Millisecond

// logsMachinePoll is how often --follow asks whether the machine is
// still there: that lists the vm machines and asks the container engine.
var logsMachinePoll = 2 * time.Second

// logsFlags returns the flag set of logs: one bool per source, follow,
// path and raw.
func logsFlags() (fl *flag.FlagSet, sources map[string]*bool, follow, path, raw *bool) {
	fl = newFlags("logs")
	sources = map[string]*bool{}
	for _, s := range logSources {
		sources[s.name] = fl.Bool(s.name, false, "show "+s.about)
	}
	follow = fl.Bool("follow", false, "keep printing new lines")
	path = fl.Bool("path", false, "print the log paths only")
	raw = fl.Bool("raw", false, "print the log unchanged, with escape codes")
	return fl, sources, follow, path, raw
}

// logs shows the logs of the project: an overview of all, or the ones
// asked for in whole.
func logs(ctx context.Context, args []string) error {
	fl, sources, follow, path, raw := logsFlags()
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
	p, _, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	var picked []logSource
	for _, s := range logSources {
		if *sources[s.name] {
			picked = append(picked, s)
		}
	}
	if *path && *follow {
		commandError("logs", "--path and --follow do not go together")
	}
	if *raw && (*path || *follow || len(picked) == 0) {
		commandError("logs", "--raw goes with a log asked for (%s), not with --path or --follow", logOptions())
	}
	m, backend := logsBackend(ctx, p)
	if err := checkSources(p, backend, picked); err != nil {
		return err
	}
	picked = withOutput(p, m, askedOf(backend, picked))
	has := withOutput(p, m, sourcesOf(backend, logSources))
	if *follow {
		if len(picked) == 0 {
			picked = has
		}
		there := machineThere(p, backend)
		if onlyBuilder(picked) {
			// Not the project's: they go on without its machine.
			there = nil
		}
		var files []logFile
		for _, s := range picked {
			if s.output {
				files = append(files, logFile{name: s.name, out: s.writeOutput})
				continue
			}
			file, err := s.file(p)
			if err != nil {
				return err
			}
			files = append(files, logFile{name: s.name, path: file, rotates: s.rotates})
		}
		return followLogs(ctx, os.Stdout, os.Stderr, files, there)
	}
	if len(picked) == 0 {
		if *path {
			return printLogPaths(os.Stdout, os.Stderr, p, m, has)
		}
		return logsOverview(ctx, os.Stdout, p, has)
	}
	if *path {
		return printLogPaths(os.Stdout, os.Stderr, p, m, picked)
	}
	return pageLogs(ctx, p, picked, *raw)
}

// logOptions are the options of the logs, for an error: "--build,
// --bridge, ..., --bootstrap or --bootstrap-net".
func logOptions() string {
	var o []string
	for _, s := range logSources {
		o = append(o, "--"+s.name)
	}
	return strings.Join(o[:len(o)-1], ", ") + " or " + o[len(o)-1]
}

// noLogYet is the error for the log of source s, which is not there.
func noLogYet(p *project.Project, s logSource) error {
	if s.builder {
		return fmt.Errorf("no %s log yet: %s", s.name, s.none)
	}
	if s.output {
		return fmt.Errorf("%s has no %s yet: its container %s is not there", p.Name, s.name, p.VM())
	}
	return fmt.Errorf("%s has no %s log yet", p.Name, s.name)
}

// printLogPaths prints the path of each of the sources, there yet or not,
// to w. An output source (a container's console) has none: a note on
// stderr names the engine's command that shows it; asked for alone, that
// is an error (a script's less $(...) gets no empty path).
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

// logParts are the files the log at path is made of, oldest first: its
// rotated part (bridge.Old) if it rotates and that is there, then path.
func logParts(path string, rotates bool) []string {
	if rotates {
		if _, err := os.Stat(bridge.Old(path)); err == nil {
			return []string{bridge.Old(path), path}
		}
	}
	return []string{path}
}

// tailParts is tailLines of a log made of parts (logParts): the last n
// lines of the last part, and of the ones before when it has fewer.
func tailParts(parts []string, n int) (lines []string, more bool, err error) {
	for i := len(parts) - 1; i >= 0; i-- {
		l, m, err := tailLines(parts[i], n-len(lines))
		if err != nil {
			if i < len(parts)-1 && errors.Is(err, fs.ErrNotExist) {
				// The rotated part went since logParts looked.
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

// logsOverview writes, for each of p's logs sources, a heading (its
// name, when it last changed, its path; an output source's says whose
// output it is) and its last lines.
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
				// The engine's: the other logs still show.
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

// writeTail writes the last lines of p's log s for the overview; more:
// it has more, which the hint names the command of.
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

// outputTail is tailLines of the output source s: its last n lines, and
// whether it has more.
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

// logLines are the lines of b: a "\r" ends a line too (progress bars),
// empty lines are left out.
func logLines(b []byte) (lines []string) {
	for _, l := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// tailLines returns the last n lines of the file at path, and whether it
// has more. A "\r" ends a line too (progress bars), empty lines are left
// out.
func tailLines(path string, n int) (lines []string, more bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	// Logs stay small (the bridge's is cut), but a build log can be
	// long: only its end counts.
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

// shortLine is l cut after limit characters, saying how much more there
// is: the overview's lines stay lines (the whole log has them whole).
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

// pageLogs shows the sources of p in whole: through $PAGER (else less) on
// a terminal, else straight to stdout. More than one get a heading each.
// The machine wrote much of them (the console is its, the bridge log
// holds its requests): its escape sequences are taken out (plainWriter,
// ui.Plain), on a terminal and into a pipe or file alike, as `vmchamp
// logs --console | less -R` reaches a terminal too (audit B5); raw
// leaves them in. An output source (a container's) is read before the
// pager starts: one not there is an error then, as a log file not there.
func pageLogs(ctx context.Context, p *project.Project, sources []logSource, raw bool) error {
	var files []string
	outputs := map[int]*bytes.Buffer{}
	for i, s := range sources {
		if s.output {
			var b bytes.Buffer
			err := s.writeOutput(ctx, &b, engine.OutputOptions{})
			switch {
			case errors.Is(err, engine.ErrNoOutput):
				if len(sources) == 1 {
					return noLogYet(p, s)
				}
			case err != nil:
				return err
			default:
				outputs[i] = &b
			}
			files = append(files, "")
			continue
		}
		file, err := s.file(p)
		if err != nil {
			return err
		}
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			if len(sources) == 1 {
				return noLogYet(p, s)
			}
		} else if err != nil {
			return err
		}
		files = append(files, file)
	}
	w, done, err := pager(ctx)
	if err != nil {
		return err
	}
	if !raw {
		// No escape sequences of the machine's on a terminal, whatever
		// $PAGER or $LESS let through, nor in a pipe to one.
		lw, pdone := &plainWriter{w: w}, done
		w, done = lw, func() error { lw.Flush(); return pdone() }
	}
	for i, s := range sources {
		if len(sources) > 1 {
			if i > 0 {
				fmt.Fprintln(w)
			}
			about := files[i]
			if s.output {
				about = outputAbout(p)
			}
			fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim(about))
		}
		if s.output {
			b := outputs[i]
			if b == nil {
				fmt.Fprintln(w, ui.Dim("none yet"))
				continue
			}
			if _, err := w.Write(b.Bytes()); err != nil && !isPipeClosed(err) {
				done()
				return err
			}
			continue
		}
		if _, err := os.Stat(files[i]); errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(w, ui.Dim("none yet"))
			continue
		}
		if err := copyParts(w, logParts(files[i], s.rotates)); err != nil && !isPipeClosed(err) {
			done()
			return err
		}
	}
	return done()
}

// copyParts writes the parts of a log (logParts) to w, in their order.
// A rotated part gone since logParts looked is left out.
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

// pager returns where to write a long output: the stdin of $PAGER (else
// less) when stdout is a terminal, else stdout. done waits for the pager.
func pager(ctx context.Context) (w io.Writer, done func() error, err error) {
	pg, _ := pagerCommand()
	if !stdoutTerminal() || pg == "" {
		return os.Stdout, func() error { return nil }, nil
	}
	return startPager(ctx, pg)
}

// pagerCommand is the pager to use: $PAGER, else less if there is one,
// else "" (none). isLess tells that it is less, which takes +Ng.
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

// startPager starts the shell command pg with its stdin as w; done
// closes it and waits for the pager to quit. If pg does not start, w is
// stdout.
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

// isPipeClosed tells the error of a write to a pager the user quit.
func isPipeClosed(err error) bool {
	return errors.Is(err, os.ErrClosed) || errors.Is(err, fs.ErrClosed) || strings.Contains(err.Error(), "broken pipe")
}

// logFile is a log to follow: its source's name, its path and whether
// it rotates (logSource.rotates); or, with out, no file but a machine's
// output (logSource.out).
type logFile struct {
	name, path string
	rotates    bool
	out        func(ctx context.Context, w io.Writer, o engine.OutputOptions) error
}

// logLabel goes before each line of the log name when following: the
// name dimmed and as wide as the longest, so the lines stay aligned.
func logLabel(name string) string {
	return ui.Dim(fmt.Sprintf("%-*s │", logNameWidth(), name)) + " "
}

// logNameWidth is the length of the longest name of logSources.
func logNameWidth() int {
	wd := 0
	for _, s := range logSources {
		wd = max(wd, len(s.name))
	}
	return wd
}

// machineThere returns whether p's own machine is there, on either
// backend. When it is not found and a
// backend failed to answer, that is the error: not a machine gone. The
// host's engine counts only for backend container (p's at the start): one
// that does not answer (no permission, say) does not keep a VM's logs
// from stopping.
func machineThere(p *project.Project, backend string) func(ctx context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		ms, err, cerr := installedMachines(ctx)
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

// followLogs writes the end of each of the files (its last logsTail
// lines) to w and then the lines added to them, until ctx is done, like
// tail -F: a file that does not exist yet, or is written anew (a new
// build, a cut bridge log), is read from its start. A log that rotates
// starts with the end of its rotated part when it has fewer lines than
// that, and at a rotation the rest of the old file comes before the new
// one. Each line goes after
// its log's label and through ui.Plain, a whole line at a time: one loop
// reads the files in turn, so the lines of two never mix. A line without
// its end yet waits until its file stays quiet for a poll. That a file
// is not there yet goes to stderr.
//
// there, if not nil, tells whether the machine is there; it is asked
// every logsMachinePoll, and at once when a log goes away. Once it was
// there and is no more (removed), followLogs writes what the logs still
// hold, says so on stderr and returns nil. Without a machine at the
// start it waits for one; an error of there counts as nothing seen.
//
// An output (logFile.out: a container's) is followed beside, by
// followOutput, until followLogs returns: the lines of each still come
// whole (lockedWriter).
func followLogs(ctx context.Context, w, stderr io.Writer, all []logFile, there func(context.Context) (bool, error)) error {
	var files []logFile
	var outputs []logFile
	for _, f := range all {
		if f.out != nil {
			outputs = append(outputs, f)
		} else {
			files = append(files, f)
		}
	}
	if len(outputs) > 0 {
		w, stderr = &lockedWriter{w: w}, &lockedWriter{w: stderr}
		octx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		defer func() { cancel(); wg.Wait() }()
		for _, f := range outputs {
			wg.Go(func() { followOutput(octx, w, stderr, f) })
		}
	}
	type tail struct {
		logFile
		out     *plainWriter
		off     int64
		seen    bool        // the file was there at the last look
		waiting bool        // its "no log yet" was said
		last    os.FileInfo // the file read at the last look, nil if none
	}
	tails := make([]*tail, len(files))
	for i, f := range files {
		off, err := tailOffset(f.path, logsTail)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		tails[i] = &tail{logFile: f, out: &plainWriter{w: w, label: logLabel(f.name)}, off: off, seen: err == nil}
		if err == nil && f.rotates {
			// Too few lines since the last rotation: the end of the part
			// before.
			if lines, more, err := tailLines(f.path, logsTail); err == nil && !more && len(lines) < logsTail {
				old := bridge.Old(f.path)
				if o, err := tailOffset(old, logsTail-len(lines)); err == nil {
					if _, err := copyFrom(tails[i].out, old, o); err != nil {
						return err
					}
					tails[i].out.Flush()
				}
			}
		}
	}
	// read writes what was added to each file; it tells whether one that
	// was there went away.
	read := func() (vanished bool, err error) {
		for _, t := range tails {
			fi, err := os.Stat(t.path)
			grew := false
			if t.last != nil && (errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(fi, t.last)) {
				// Another file, or none: rotated, removed or made anew.
				rotated := false
				if t.rotates {
					old := bridge.Old(t.path)
					if ofi, err := os.Stat(old); err == nil && os.SameFile(ofi, t.last) {
						// What was written to it before it rotated.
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
					// The new file is not made yet: it comes, so no "no
					// log yet" and nothing vanished.
					t.seen, t.waiting = false, true
					continue
				}
			}
			switch {
			case errors.Is(err, fs.ErrNotExist):
				vanished = vanished || t.seen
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
	machine := false // the machine was seen
	var asked time.Time
	if there != nil {
		machine, _ = there(ctx)
		asked = time.Now()
	}
	for {
		vanished, err := read()
		if err != nil {
			return err
		}
		if there != nil && (vanished || time.Since(asked) >= logsMachinePoll) {
			ok, err := there(ctx)
			asked = time.Now()
			switch {
			case err != nil || ctx.Err() != nil:
				// No answer: the machine may well be there.
			case ok:
				machine = true
			case machine:
				// What was written up to its end.
				if _, err := read(); err != nil {
					return err
				}
				flush()
				fmt.Fprintln(stderr, ui.Dim("machine removed, stopping"))
				return nil
			}
		}
		for _, t := range tails {
			if !t.seen && !t.waiting {
				fmt.Fprintln(stderr, logLabel(t.name)+ui.Dim("no log yet, waiting for it"))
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

// followOutput writes the output of f (logFile.out) to w after its
// label, as followLogs the files: its last logsTail lines, then what
// comes, until ctx is done. When the machine stops, or is not there (yet),
// it asks again every logsMachinePoll, for what came after the last line
// it wrote (stampWriter): a started machine's boot. Why there is nothing
// goes to stderr, once.
func followOutput(ctx context.Context, w, stderr io.Writer, f logFile) {
	pw := &plainWriter{w: w, label: logLabel(f.name)}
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
			fmt.Fprintln(stderr, logLabel(f.name)+ui.Dim(why))
		}
		said = why
		o = engine.OutputOptions{Follow: true, Timestamps: true, Since: sw.last}
		if sw.last.IsZero() && sw.wrote {
			// Lines without a time: from now on.
			o.Since = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(logsMachinePoll):
		}
	}
}

// stampWriter writes the lines written to it, each with its time first
// (engine.OutputOptions.Timestamps), to w without it; a line not after
// the last one's time is left out: asked again since that second, the
// engine sends it again. last is the time of the last line written,
// wrote whether any was.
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

// line writes one line, with its time first, without it.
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

// Flush writes a last line without its end.
func (s *stampWriter) Flush() {
	if len(s.buf) > 0 {
		s.line(s.buf)
		s.buf = nil
	}
}

// lockedWriter writes to w one Write at a time: plainWriter's lines of
// several goroutines do not mix.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// tailOffset returns where the last n lines of the file at path begin.
// Like tailLines it looks at the file's end only.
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
				// The window's first line is cut off: from the next.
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

// copyFrom writes the file at path from offset off to w; it returns how
// many bytes it wrote.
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

// logsCommand is the command that shows p's log source in whole, for
// hints and errors: the project named unless it is the current
// directory's.
func logsCommand(p *project.Project, source string) string {
	c := "vmchamp logs --" + source
	if !slices.ContainsFunc(logSources, func(s logSource) bool { return s.name == source && s.builder }) && otherProject(p) != "" {
		c += " " + projectArgs(p)[0]
	}
	return ui.Cyan(c)
}

// stdoutTerminal tells whether stdout is a terminal.
func stdoutTerminal() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// lineMax is the most of a line plainWriter holds back: the machine's
// may not end.
const lineMax = 4 << 10

// plainWriter writes what is written to it to w line by line, each made
// safe with ui.Plain and after label. A "\r" ends a line too (progress
// bars), "\r\n" and "\r\r\n" (a tty's, of systemd's "\r\n") one; Flush
// writes a last line without its end.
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

// Flush writes what is left as a line of its own.
func (p *plainWriter) Flush() {
	if len(p.buf) > 0 {
		fmt.Fprintln(p.w, p.label+ui.Plain(string(p.buf)))
		p.buf = nil
	}
}
