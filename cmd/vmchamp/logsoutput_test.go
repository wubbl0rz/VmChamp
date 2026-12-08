package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeOutput stands for the engine (logsOutput) of p's container, which
// printed text (nil: none, not there), and for logsMachine: it is the
// machine of p while text is not nil. It keeps the options of each call.
type fakeOutput struct {
	mu   sync.Mutex
	text *string
	opts []engine.OutputOptions
}

func stubOutput(t *testing.T, p *project.Project, text *string) *fakeOutput {
	t.Helper()
	f := &fakeOutput{text: text}
	om, oo := logsMachine, logsOutput
	t.Cleanup(func() { logsMachine, logsOutput = om, oo })
	logsMachine = func(context.Context, *project.Project, io.Writer) (*engine.Machine, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.text == nil {
			return nil, nil
		}
		return &engine.Machine{Name: p.VM(), Backend: engine.BackendContainer}, nil
	}
	logsOutput = func(ctx context.Context, m *engine.Machine, w io.Writer, o engine.OutputOptions) error {
		f.mu.Lock()
		f.opts = append(f.opts, o)
		text := f.text
		f.mu.Unlock()
		if m.Name != p.VM() {
			return fmt.Errorf("output of %s", m.Name)
		}
		if text == nil {
			return engine.ErrNoOutput
		}
		lines := strings.SplitAfter(*text, "\n")
		if o.Tail > 0 && len(lines) > o.Tail+1 {
			lines = lines[len(lines)-o.Tail-1:] // the last is "" after the last "\n"
		}
		io.WriteString(w, strings.Join(lines, ""))
		return nil
	}
	return f
}

// containerSources are the logs of p's container machine (logs's).
func containerSources(t *testing.T, p *project.Project) []logSource {
	t.Helper()
	m, backend := logsBackend(context.Background(), p)
	return withOutput(p, m, sourcesOf(backend, logSources))
}

// The overview of a container machine has its console: the end of its
// output, with the hint of the whole; none yet without a container.
func TestLogsOverviewContainerConsole(t *testing.T) {
	p := isolatedProject(t)
	var b strings.Builder
	b.WriteString("\x1b]0;title\x07systemd 257 running in system mode\n")
	for i := range logsTail + 3 {
		fmt.Fprintf(&b, "[  OK  ] Started unit %d.\n", i)
	}
	text := b.String()
	f := stubOutput(t, p, &text)
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, containerSources(t, p)); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"\nconsole  the output of the container " + p.VM() + "\n",
		"... the whole log: vmchamp logs --console",
		"  [  OK  ] Started unit 3.\n",
		"  [  OK  ] Started unit 22.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("overview has no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "unit 2.\n") || strings.Contains(got, "systemd 257") {
		t.Errorf("overview shows more than %d lines:\n%s", logsTail, got)
	}
	if len(f.opts) != 1 || f.opts[0] != (engine.OutputOptions{Tail: logsTail + 1}) {
		t.Errorf("asked %+v", f.opts)
	}

	f.text = nil
	out.Reset()
	if err := logsOverview(context.Background(), &out, p, containerSources(t, p)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nconsole  none yet\n") {
		t.Errorf("overview without a container:\n%s", out.String())
	}
}

// An engine that fails shows in the console's heading; the overview goes
// on.
func TestLogsOverviewContainerConsoleFails(t *testing.T) {
	p := isolatedProject(t)
	text := ""
	stubOutput(t, p, &text)
	logsOutput = func(context.Context, *engine.Machine, io.Writer, engine.OutputOptions) error {
		return errors.New("the engine is down")
	}
	var out strings.Builder
	if err := logsOverview(context.Background(), &out, p, containerSources(t, p)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "bridge  none yet\n\nconsole  the engine is down\n") {
		t.Errorf("overview:\n%s", out.String())
	}
}

// logs --console of a container shows its whole output, without the
// machine's escape sequences unless --raw; without a container it is an
// error.
func TestLogsConsoleOfContainer(t *testing.T) {
	p := isolatedProject(t)
	text := "\x1b]52;c;aGk=\x07systemd 257 running\nWelcome to Debian\n"
	f := stubOutput(t, p, &text)
	ctx := context.Background()
	if got := stdoutOf(t, func() error { return logs(ctx, []string{"--console", p.Dir}) }); got != "systemd 257 running\nWelcome to Debian\n" {
		t.Errorf("logs --console: %q", got)
	}
	if len(f.opts) == 0 || f.opts[len(f.opts)-1] != (engine.OutputOptions{}) {
		t.Errorf("asked %+v, want all", f.opts)
	}
	if got := stdoutOf(t, func() error { return logs(ctx, []string{"--console", "--raw", p.Dir}) }); got != text {
		t.Errorf("logs --console --raw: %q", got)
	}
	got := stdoutOf(t, func() error { return logs(ctx, []string{"--console", "--bridge", p.Dir}) })
	if !strings.Contains(got, "bridge  ") || !strings.Contains(got, "console  the output of the container "+p.VM()+"\nsystemd 257 running\n") {
		t.Errorf("logs --console --bridge:\n%s", got)
	}

	// No container, the settings' backend container.
	f.text = nil
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("backend = \""+engine.BackendContainer+"\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := logs(ctx, []string{"--console", p.Dir}); err == nil ||
		err.Error() != p.Name+" has no console yet: its container "+p.VM()+" is not there" {
		t.Errorf("logs --console without a container: %v", err)
	}
}

// --path: the console of a container is no file. With the others it is
// left out, a note on stderr naming the engine's command; asked for alone
// that is an error.
func TestLogsPathContainerConsole(t *testing.T) {
	p := isolatedProject(t)
	text := "hi\n"
	stubOutput(t, p, &text)
	m := &engine.Machine{Name: p.VM(), Backend: engine.BackendContainer}
	sources := containerSources(t, p)
	var out, errOut strings.Builder
	if err := printLogPaths(&out, &errOut, p, m, sources); err != nil {
		t.Fatal(err)
	}
	build, _ := p.BuildLogFile()
	bridge, _ := p.BridgeLogFile()
	if out.String() != build+"\n"+bridge+"\n" {
		t.Errorf("paths %q", out.String())
	}
	if got := ui.Plain(errOut.String()); got != "console: no file, the container's output: docker logs "+p.VM() {
		t.Errorf("stderr %q", got)
	}
	console := sources[slices.IndexFunc(sources, func(s logSource) bool { return s.name == "console" })]
	m.Engine = engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock"}
	err := printLogPaths(&out, &errOut, p, m, []logSource{console})
	if err == nil || !strings.Contains(ui.Plain(err.Error()), "console is no file") || !strings.Contains(ui.Plain(err.Error()), "podman logs "+p.VM()) {
		t.Errorf("--path --console: %v", err)
	}
}

// stamped is line as the engine sends it with Timestamps: its time first.
func stamped(at time.Time, line string) string {
	return at.UTC().Format(time.RFC3339Nano) + " " + line + "\n"
}

// --follow of a container's output: its end, then what comes, after its
// label; when the container stops, again from after the last line
// (since its second, the lines of which come again and are left out),
// until followLogs ends, whose ctx ends the stream.
func TestFollowLogsContainerOutput(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 10, 0, 0, 100, time.UTC)
	var mu sync.Mutex
	var asked []engine.OutputOptions
	stream := make(chan string)
	streamEnded := make(chan struct{})
	out := func(ctx context.Context, w io.Writer, o engine.OutputOptions) error {
		mu.Lock()
		asked = append(asked, o)
		n := len(asked)
		mu.Unlock()
		switch n {
		case 1: // running, then stopped
			io.WriteString(w, stamped(t0, "Welcome to Debian")+stamped(t0.Add(time.Millisecond), "\x1b[1mlogin:\x1b[0m"))
			return nil
		case 2: // started again: since the last line's second
			io.WriteString(w, stamped(t0, "Welcome to Debian")+stamped(t0.Add(time.Millisecond), "login:")+
				stamped(t0.Add(time.Second), "systemd 257 running"))
			for {
				select {
				case l := <-stream:
					io.WriteString(w, l)
				case <-ctx.Done():
					close(streamEnded)
					return nil
				}
			}
		}
		return errors.New("asked again")
	}
	o, errOut, stop := following(t, logFile{name: "console", out: out})
	l := logLabel("console")
	waitFor(t, o, l+"Welcome to Debian\n"+l+"login:\n"+l+"systemd 257 running\n")
	stream <- stamped(t0.Add(2*time.Second), "Reached target multi-user.target")
	waitFor(t, o, l+"Welcome to Debian\n"+l+"login:\n"+l+"systemd 257 running\n"+l+"Reached target multi-user.target\n")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-streamEnded:
	default:
		t.Error("the stream goes on after followLogs returned")
	}
	if errOut.String() != "" {
		t.Errorf("stderr %q", errOut.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 2 || asked[0] != (engine.OutputOptions{Tail: logsTail, Follow: true, Timestamps: true}) ||
		asked[1] != (engine.OutputOptions{Follow: true, Timestamps: true, Since: t0.Add(time.Millisecond)}) {
		t.Errorf("asked %+v", asked)
	}
}

// Following without a container yet: the note once, then its output when
// it comes; beside a log file, the lines of each whole.
func TestFollowLogsContainerOutputLater(t *testing.T) {
	p := isolatedProject(t)
	f := stubOutput(t, p, nil)
	src := withOutput(p, nil, []logSource{{name: "console", output: true}})[0]
	o, errOut, stop := following(t, logFile{name: "console", out: src.writeOutput})
	l := logLabel("console")
	waitFor(t, errOut, l+ui.Dim("no output yet, waiting for its container")+"\n")
	text := stamped(time.Now(), "systemd 257 running")
	f.mu.Lock()
	f.text = &text
	f.mu.Unlock()
	waitFor(t, o, l+"systemd 257 running\n")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if errOut.String() != l+ui.Dim("no output yet, waiting for its container")+"\n" {
		t.Errorf("stderr %q", errOut.String())
	}
}
