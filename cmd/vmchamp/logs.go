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
	console bool // only of a backend with a console (Caps.Console)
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
	{name: "build", about: "the output of the last build of the image", file: (*project.Project).BuildLogFile},
	{name: "bridge", about: "what the machine asked of the host\n(vmchamp-open, -copy, -forward), the helper's connection,\nwhat the machine's network refused (filtered: by its rules)\nand the vm's clock set to the host's",
		file: (*project.Project).BridgeLogFile, rotates: true},
	{name: "console", about: "the serial console of a machine of the backend vm\n(the kernel's and the boot's messages)", console: true, rotates: true},
	{name: "builder", about: "the serial console of the builder of the backend vm,\nthe VM that makes the vms' disks, of all projects: its last boot",
		file: builderFile(engine.BuilderConsoleLog), rotates: true, builder: true, none: noBuilderYet},
	{name: "builder-net", about: "the log of the network helper (netd) of the builder\nof the backend vm, of all projects",
		file: builderFile(engine.BuilderNetLog), builder: true, none: noBuilderYet},
	{name: "bootstrap", about: "the console of the last bootstrap of the builder\nof the backend vm, of all projects",
		file: builderFile(engine.BootstrapLog), builder: true, none: noBootstrapYet},
	{name: "bootstrap-net", about: "the log of the network helper (netd) of the last\nbootstrap of the builder of the backend vm, of all projects",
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

// sourcesOf are those of sources a machine of backend has, for it: the
// console only with Caps.Console (vm), the backend's; the builder's only
// with buildsDisks. Of backend "" (not known: no machine, no settings)
// the console of each backend that has one.
func sourcesOf(backend string, sources []logSource) []logSource {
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
		for _, b := range consoles {
			s.file = consoleFile(b)
			out = append(out, s)
		}
	}
	return out
}

// logsMachine finds p's machine for logs; the tests stub it.
var logsMachine = ownVM

// logsBackend is the backend of p's machine, the one its saved settings
// name only without a machine (or when it cannot be found): after setup
// changed the backend, the machine there until the next start is still
// of the old one, and its logs are its backend's.
func logsBackend(ctx context.Context, p *project.Project) string {
	if m, err := logsMachine(ctx, p, io.Discard); err == nil && m != nil {
		return m.Backend
	}
	return savedBackend(p)
}

// checkSources fails for the first of picked that p, on backend, lacks.
// The builder's are there for any.
func checkSources(p *project.Project, backend string, picked []logSource) error {
	has := sourcesOf(backend, picked)
	for _, s := range picked {
		if !s.builder && !slices.ContainsFunc(has, func(h logSource) bool { return h.name == s.name }) {
			return fmt.Errorf("%s is on the backend %s: only machines of the backend %s have a %s log", p.Name, backend,
				strings.Join(engine.BackendsWith(func(c engine.Caps) bool { return c.Console }), " or "), s.name)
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
		sources[s.name] = fl.Bool(s.name, false, "show only "+s.about)
	}
	follow = fl.Bool("follow", false, "show the end, then new lines, until Ctrl+C or the machine\nis removed (-f too): of the logs asked for, else of all,\neach line labeled")
	path = fl.Bool("path", false, "only print the paths of the logs (of one that rotated\nits older part too, first)")
	raw = fl.Bool("raw", false, "with a log asked for: its bytes as they are; without it,\nthe escape sequences the machine wrote are taken out,\nalso into a pipe or file")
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
	backend := logsBackend(ctx, p)
	if err := checkSources(p, backend, picked); err != nil {
		return err
	}
	picked = askedOf(backend, picked)
	has := sourcesOf(backend, logSources)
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
			file, err := s.file(p)
			if err != nil {
				return err
			}
			files = append(files, logFile{s.name, file, s.rotates})
		}
		return followLogs(ctx, os.Stdout, os.Stderr, files, there)
	}
	if len(picked) == 0 {
		if *path {
			return printLogPaths(p, has)
		}
		return logsOverview(os.Stdout, p, has)
	}
	if *path {
		return printLogPaths(p, picked)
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
	return fmt.Errorf("%s has no %s log yet", p.Name, s.name)
}

// printLogPaths prints the path of each of the sources, there yet or not.
func printLogPaths(p *project.Project, sources []logSource) error {
	for _, s := range sources {
		file, err := s.file(p)
		if err != nil {
			return err
		}
		for _, part := range logParts(file, s.rotates) {
			fmt.Println(part)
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
// name, when it last changed, its path) and its last lines.
func logsOverview(w io.Writer, p *project.Project, sources []logSource) error {
	for i, s := range sources {
		file, err := s.file(p)
		if err != nil {
			return err
		}
		if i > 0 {
			fmt.Fprintln(w)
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
		if len(lines) == 0 {
			fmt.Fprintln(w, "  "+ui.Dim("(empty)"))
			continue
		}
		if more {
			fmt.Fprintln(w, "  "+ui.Dim(fmt.Sprintf("... the whole log: %s", logsCommand(p, s.name))))
		}
		for _, l := range lines {
			fmt.Fprintln(w, "  "+shortLine(ui.Plain(l), logsLineMax))
		}
	}
	return nil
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
	for _, l := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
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
// leaves them in.
func pageLogs(ctx context.Context, p *project.Project, sources []logSource, raw bool) error {
	var files []string
	for _, s := range sources {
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
			fmt.Fprintf(w, "%s  %s\n", ui.Bold(s.name), ui.Dim(files[i]))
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
// it rotates (logSource.rotates).
type logFile struct {
	name, path string
	rotates    bool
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
func followLogs(ctx context.Context, w, stderr io.Writer, files []logFile, there func(context.Context) (bool, error)) error {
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
// bars); Flush writes a last line without its end.
type plainWriter struct {
	w      io.Writer
	label  string // goes before each line
	buf    []byte
	lastCR bool // the last line ended in "\r": a "\n" right after ends no line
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
		if end == '\n' && i == 0 && p.lastCR {
			p.lastCR = false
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
