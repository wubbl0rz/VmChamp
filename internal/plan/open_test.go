package plan

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openshift/imagebuilder"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Every distro's image gets vmchamp-open, root's, 0755, byte for byte.
func TestOpenStep(t *testing.T) {
	t.Parallel()
	script := openScriptText()
	if regexp.MustCompile(`@[A-Z]+@`).MatchString(script) {
		t.Fatalf("placeholder left in the script:\n%s", script)
	}
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	re := regexp.MustCompile(`(?m)^RUN set -e; umask 022; echo '::vmchamp::step vmchamp-open'; printf '%s' '([A-Za-z0-9+/=]+)' \| base64 -d > ` +
		regexp.QuoteMeta(OpenCommand) + `; chown root:root ` + regexp.QuoteMeta(OpenCommand) + `; chmod 755 ` + regexp.QuoteMeta(OpenCommand) +
		`; ln -sf vmchamp-open /usr/local/bin/vmchamp-zed; ln -sf vmchamp-open /usr/local/bin/vmchamp-code; ln -sf vmchamp-open /usr/local/bin/vmchamp-cursor; ln -sf vmchamp-open /usr/local/bin/vmchamp-jetbrains; ln -sf vmchamp-open /usr/local/bin/vmchamp-forward; ln -sf vmchamp-open /usr/local/bin/vmchamp-copy; ln -sf vmchamp-open /usr/local/bin/vmchamp-notify; ln -sf vmchamp-open /usr/local/bin/vmchamp-confirm` +
		`; mkdir -p /usr/share/bash-completion/completions; printf '%s' '([A-Za-z0-9+/=]+)' \| base64 -d > ` + regexp.QuoteMeta(ForwardCompletion) +
		`; chmod 644 ` + regexp.QuoteMeta(ForwardCompletion) +
		`; printf '%s' '([A-Za-z0-9+/=]+)' \| base64 -d > ` + regexp.QuoteMeta(OpenCompletion) + `; chmod 644 ` + regexp.QuoteMeta(OpenCompletion) +
		`; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-zed; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-code; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-cursor; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-jetbrains; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-copy; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-notify; ln -sf vmchamp-open /usr/share/bash-completion/completions/vmchamp-confirm$`)
	for _, d := range slices.Concat(Distros, MoreDistros) {
		df, _ := BaseDockerfile(p, d, Host{}, false)
		m := re.FindAllStringSubmatch(df, -1)
		if len(m) != 1 {
			t.Fatalf("%s: no single vmchamp-open step in:\n%s", d.Name, df)
		}
		got, err := base64.StdEncoding.DecodeString(m[0][1])
		if err != nil || string(got) != script {
			t.Errorf("%s: the step does not hold the script (%v)", d.Name, err)
		}
		if got, err := base64.StdEncoding.DecodeString(m[0][2]); err != nil || string(got) != forwardCompletionText() {
			t.Errorf("%s: the step does not hold the completion (%v)", d.Name, err)
		}
		if got, err := base64.StdEncoding.DecodeString(m[0][3]); err != nil || string(got) != openCompletionText() {
			t.Errorf("%s: the step does not hold vmchamp-open's completion (%v)", d.Name, err)
		}
		if i, j := strings.Index(df, "step vmchamp-open"), strings.Index(df, "step ssh and boot"); i < 0 || j < i {
			t.Errorf("%s: vmchamp-open must come before ssh and boot", d.Name)
		}
		if _, err := imagebuilder.ParseDockerfile(strings.NewReader(df)); err != nil {
			t.Errorf("%s: does not parse: %v", d.Name, err)
		}
	}
	// The step's own shell line, run for real with the target moved.
	dir := t.TempDir()
	target := filepath.Join(dir, "vmchamp-open")
	line := strings.TrimPrefix(strings.TrimSuffix(openStep(), "\n"), "RUN ")
	line = strings.ReplaceAll(line, "chown root:root "+OpenCommand+"; ", "")
	line = strings.ReplaceAll(line, filepath.Dir(OpenCommand)+"/", dir+"/")
	line = strings.ReplaceAll(line, filepath.Dir(ForwardCompletion), dir+"/completions")
	if strings.Contains(line, filepath.Dir(OpenCommand)) || strings.Contains(line, "/usr/share") {
		t.Fatalf("step still writes outside the test: %s", line)
	}
	if out, err := exec.Command("sh", "-c", line).CombinedOutput(); err != nil {
		t.Fatalf("step: %v\n%s", err, out)
	}
	for _, e := range bridge.Editors {
		if b, err := os.ReadFile(filepath.Join(dir, e.Command)); err != nil || string(b) != script {
			t.Errorf("%s: not a link to the script (%v)", e.Command, err)
		}
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != script {
		t.Errorf("installed script differs (%v)", err)
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("mode: %v %v", fi.Mode(), err)
	}
	comp := filepath.Join(dir, "completions", "vmchamp-forward")
	if b, err := os.ReadFile(comp); err != nil || string(b) != forwardCompletionText() {
		t.Errorf("installed completion differs (%v)", err)
	}
	if fi, err := os.Stat(comp); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("completion mode: %v %v", fi.Mode(), err)
	}
	for _, n := range []string{"vmchamp-open", "vmchamp-copy", "vmchamp-code", "vmchamp-notify"} {
		if b, err := os.ReadFile(filepath.Join(dir, "completions", n)); err != nil || string(b) != openCompletionText() {
			t.Errorf("completion of %s differs (%v)", n, err)
		}
	}
}

// openShells are sh and the other installed shells, each binary once (sh is dash on Debian).
func openShells(t *testing.T) map[string][]string {
	shells := map[string][]string{}
	seen := map[string]string{}
	for _, argv := range [][]string{{"sh"}, {"bash", "--posix"}, {"dash"}, {"busybox", "sh"}} {
		name := argv[0]
		p, err := exec.LookPath(name)
		if err == nil {
			p, err = filepath.EvalSymlinks(p)
		}
		switch {
		case err != nil:
			t.Logf("no %s, skipped", name)
		case seen[p] != "":
			t.Logf("%s is %s, skipped", name, seen[p])
		default:
			seen[p] = name
			shells[name] = argv
		}
	}
	if len(shells) == 0 {
		t.Skip("no sh")
	}
	return shells
}

// openEnv is a machine for vmchamp-open.
type openEnv struct {
	t      *testing.T
	shell  []string
	script string // path of vmchamp-open
	run    string // XDG_RUNTIME_DIR
	work   string // physical, for test paths
	// answer is the host's answer to an open request; errNoAnswer: none.
	answer func(path string) error
	// forward is the Config.Forward of withBridge's bridge.
	forward func(spec string) []string
	// clipboard is its Config.Clipboard; Fetch is the script's --copied.
	clipboard func() ([]string, bool, error)
	// notice and notifyOn are its Config.Notice and NotifyOn.
	notice   func(title, body string) (string, string)
	notifyOn func() (bool, error)
	// confirm is its Config.Confirm (vmchamp-confirm).
	confirm func(code string) string
}

var errNoAnswer = errors.New("no answer")

// testAnswerWait is far over open's limit: waiting for an answer fails
// the test, a busy host does not.
const testAnswerWait = 30

func newOpenEnv(t *testing.T, shell []string) *openEnv {
	t.Helper()
	bin := t.TempDir()
	script := filepath.Join(bin, "vmchamp-open")
	text := strings.Replace(openScriptWaits(0, 0, 0), "\naw="+strconv.Itoa(answerWait)+"\n", "\naw="+strconv.Itoa(testAnswerWait)+"\n", 1)
	if err := os.WriteFile(script, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	run := t.TempDir()
	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &openEnv{t: t, shell: shell, script: script, run: run, work: work}
}

func (e *openEnv) cmd(dir string, args ...string) *exec.Cmd {
	c := exec.Command(e.shell[0], append(append(e.shell[1:], e.script), args...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
	return c
}

// serve is a running --serve.
type serve struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string // closed on EOF
	done  chan error
}

// serve starts --serve, with args (a boot id), and checks its ready line.
func (e *openEnv) serve(args ...string) *serve {
	e.t.Helper()
	c := e.cmd(e.work, append([]string{"--serve"}, args...)...)
	// Files, not Go pipes: Wait must not wait for what children hold.
	inR, inW, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	stderr, err := os.CreateTemp(e.t.TempDir(), "stderr")
	if err != nil {
		e.t.Fatal(err)
	}
	c.Stdin, c.Stdout, c.Stderr = inR, outW, stderr
	if err := c.Start(); err != nil {
		e.t.Fatal(err)
	}
	inR.Close()
	outW.Close()
	s := &serve{cmd: c, stdin: inW, lines: make(chan string, 100), done: make(chan error, 1)}
	answer := e.answer
	go func() {
		// As the bridge does: every request with an id gets its answer.
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			l := sc.Text()
			if rest, ok := strings.CutPrefix(l, bridge.Prefix+"open "); ok {
				if enc, id, ok := strings.Cut(rest, " "); ok {
					var err error
					if answer != nil {
						p, _ := base64.StdEncoding.DecodeString(enc)
						err = answer(string(p))
					}
					if err != errNoAnswer {
						inW.WriteString(bridge.Answer(id, err))
					}
				}
			}
			s.lines <- l
		}
		close(s.lines)
	}()
	go func() { s.done <- c.Wait() }()
	e.t.Cleanup(func() {
		inW.Close()
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			e.t.Error("--serve did not end on EOF")
			c.Process.Kill()
			<-s.done
		}
		outR.Close()
		if b, _ := os.ReadFile(stderr.Name()); len(b) > 0 {
			e.t.Logf("--serve stderr: %s", b)
		}
	})
	if l := s.next(e.t); l != bridge.Prefix+"ready "+hostBoot(e.t) {
		b, _ := os.ReadFile(stderr.Name())
		e.t.Fatalf("first line %q, stderr %s", l, b)
	}
	return s
}

// hostBoot is the boot id of the machine the tests run on.
func hostBoot(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// next is the next line, "" on EOF; it fails after a few seconds.
func (s *serve) next(t *testing.T) string {
	t.Helper()
	select {
	case l := <-s.lines:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("no line from --serve")
		return ""
	}
}

// none checks that no line comes for a moment.
func (s *serve) none(t *testing.T) {
	t.Helper()
	select {
	case l, ok := <-s.lines:
		if ok {
			t.Errorf("unexpected line %q", l)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// ended waits for --serve to exit.
func (s *serve) ended(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
		s.done <- nil // for Cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("--serve did not end")
	}
}

// open runs vmchamp-open in dir, returns stderr and the error.
func (e *openEnv) open(dir string, args ...string) (string, error) {
	e.t.Helper()
	return e.openWithin(10*time.Second, dir, args...)
}

// openWithin is open for a run that may take up to limit.
func (e *openEnv) openWithin(limit time.Duration, dir string, args ...string) (string, error) {
	e.t.Helper()
	c := e.cmd(dir, args...)
	var out strings.Builder
	c.Stdout, c.Stderr = &out, &out
	start := time.Now()
	err := c.Run()
	if d := time.Since(start); d > limit {
		e.t.Errorf("vmchamp-open %q took %v", args, d)
	}
	return out.String(), err
}

func decode(t *testing.T, line string) string {
	t.Helper()
	enc, ok := strings.CutPrefix(line, bridge.Prefix+"open ")
	if !ok {
		t.Fatalf("not a request: %q", line)
	}
	enc, _, _ = strings.Cut(enc, " ") // the id
	p, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return string(p)
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenScript(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			s := e.serve()
			w := e.work
			odd := mkdir(t, filepath.Join(w, "a b'c\"d$e`f\\g;h*"))
			dash := mkdir(t, filepath.Join(w, "-dash"))
			if err := os.WriteFile(filepath.Join(odd, "f $x"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			real := mkdir(t, filepath.Join(w, "real", "sub"))
			if err := os.Symlink(filepath.Join(w, "real"), filepath.Join(w, "link")); err != nil {
				t.Fatal(err)
			}
			trailing := mkdir(t, filepath.Join(w, "nl\n"))
			if err := os.Symlink(trailing, filepath.Join(w, "tolink")); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				dir  string
				args []string
				want string
			}{
				{w, nil, w},
				{w, []string{"."}, w},
				{odd, []string{}, odd},
				{w, []string{odd}, odd},
				{w, []string{filepath.Base(odd) + "/f $x"}, filepath.Join(odd, "f $x")},
				{w, []string{"--", "-dash"}, dash},
				{dash, []string{"--", "."}, dash},
				{w, []string{"link/sub"}, real},
				{filepath.Join(w, "link"), []string{"sub/"}, real},
				{w, []string{"/"}, "/"},
				{real, []string{".."}, filepath.Join(w, "real")},
			} {
				if out, err := e.open(tc.dir, tc.args...); err != nil {
					t.Errorf("%q in %q: %v\n%s", tc.args, tc.dir, err, out)
					continue
				}
				if got := decode(t, s.next(t)); got != tc.want {
					t.Errorf("%q in %q: got %q, want %q", tc.args, tc.dir, got, tc.want)
				}
			}
			long := w
			for len(long) <= bridge.MaxPath {
				long = filepath.Join(long, strings.Repeat("x", 200))
			}
			mkdir(t, long)
			for _, tc := range []struct {
				args []string
				want string // in stderr
			}{
				{[]string{"nope"}, "no such file"},
				{[]string{"a\nb"}, "newline"},
				{[]string{trailing}, "newline"},
				{[]string{"tolink"}, "control character"},
				{[]string{"-dash"}, "unknown option"},
				{[]string{"a", "b"}, "at most one"},
				{[]string{"--", "a", "b"}, "at most one"},
				{[]string{""}, "empty"},
				{[]string{long}, "longer than"},
				{[]string{"--serve", "x"}, "x: not a boot id"},
				{[]string{"--serve", "x", "y"}, "at most a boot id"},
			} {
				out, err := e.open(w, tc.args...)
				if err == nil || !strings.Contains(out, tc.want) {
					t.Errorf("%q: %v, %q, want an error with %q", tc.args, err, out, tc.want)
				}
			}
			s.none(t)
			if out, err := e.open(w, "--help"); err != nil || !strings.Contains(out, "usage: vmchamp-open") {
				t.Errorf("--help: %v %q", err, out)
			}

			// Concurrent requests arrive whole.
			var want []string
			errs := make(chan error)
			for i := range 20 {
				// Long paths too, up to about 1800 bytes.
				d := filepath.Join(w, "many", string(rune('a'+i)))
				for range i % 9 {
					d = filepath.Join(d, strings.Repeat(string(rune('a'+i)), 200))
				}
				mkdir(t, d)
				want = append(want, d)
				go func() {
					out, err := e.open(w, d)
					if err != nil {
						err = errors.New(out)
					}
					errs <- err
				}()
			}
			for range want {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
			var got []string
			for range want {
				got = append(got, decode(t, s.next(t)))
			}
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("concurrent: got %q, want %q", got, want)
			}

			// Only well-formed request lines go through.
			fifo := filepath.Join(e.run, bridge.FIFO)
			f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			ok := bridge.Prefix + "open L3RtcA=="
			for _, l := range []string{
				"hello",
				bridge.Prefix + "ready",
				bridge.Prefix + "open ",
				bridge.Prefix + "open !!",
				bridge.Prefix + "open L3Rt cA==",
				bridge.Prefix + "open " + strings.Repeat("A", bridge.MaxLine),
				" " + ok,
				ok,
			} {
				f.WriteString(l + "\n")
			}
			f.Close()
			if l := s.next(t); l != ok {
				t.Errorf("got %q, want %q", l, ok)
			}
			s.none(t)
		})
	}
}

func TestOpenScriptServe(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			fifo := filepath.Join(e.run, bridge.FIFO)
			pidfile := filepath.Join(filepath.Dir(fifo), "serve.pid")

			// No bridge: no dir, no FIFO, not a FIFO, a FIFO no one reads.
			for i, setup := range []func(){
				func() {},
				func() { mkdir(t, filepath.Dir(fifo)); os.Chmod(filepath.Dir(fifo), 0o700) },
				func() { os.WriteFile(fifo, nil, 0o600) },
			} {
				setup()
				if out, err := e.open(e.work); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there\n") {
					t.Errorf("no bridge %d: %v %q", i, err, out)
				}
			}
			os.Remove(fifo)
			if err := exec.Command("mkfifo", "-m", "600", fifo).Run(); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if out, err := e.open(e.work); err == nil || !strings.Contains(out, "error: the host does not answer; run vmchamp start there\n") {
				t.Errorf("stale FIFO: %v %q", err, out)
			}
			t.Logf("stale FIFO: %v", time.Since(start))

			// A second --serve replaces the first, which leaves its
			// files alone.
			a := e.serve()
			b := e.serve()
			a.ended(t)
			if fi, err := os.Lstat(fifo); err != nil || fi.Mode()&os.ModeNamedPipe == 0 || fi.Mode().Perm() != 0o600 {
				t.Fatalf("FIFO after the replace: %v %v", fi, err)
			}
			if pid, _ := os.ReadFile(pidfile); strings.TrimSpace(string(pid)) == "" {
				t.Error("no pidfile")
			}
			if out, err := e.open(e.work); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if got := decode(t, b.next(t)); got != e.work {
				t.Errorf("got %q", got)
			}

			// EOF on stdin ends it, with its files.
			b.stdin.Close()
			b.ended(t)
			for _, p := range []string{fifo, pidfile} {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s left: %v", p, err)
				}
			}
			if out, err := e.open(e.work); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there\n") {
				t.Errorf("after the end: %v %q", err, out)
			}

			// A pidfile naming another process is no reason to kill it.
			sleep := exec.Command("sleep", "30")
			if err := sleep.Start(); err != nil {
				t.Fatal(err)
			}
			defer sleep.Process.Kill()
			os.WriteFile(pidfile, []byte(strconv.Itoa(sleep.Process.Pid)+"\n"), 0o600)
			c := e.serve()
			if err := sleep.Process.Signal(syscall.Signal(0)); err != nil {
				t.Errorf("sleep was killed: %v", err)
			}
			c.stdin.Close()
			c.ended(t)
		})
	}
}

// --serve <boot> serves only in that boot, else says "rebooted" (the bridge parses it).
func TestOpenScriptServeBoot(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			out, err := e.cmd(e.work, "--serve", "11111111-2222-3333-4444-555555555555").Output()
			want := bridge.Prefix + "rebooted " + hostBoot(t) + "\n"
			if err != nil || string(out) != want {
				t.Errorf("other boot: %v %q, want %q", err, out, want)
			}
			if req, err := bridge.Parse(strings.TrimSuffix(string(out), "\n")); err != nil || req.Op != "rebooted" {
				t.Errorf("Parse: %+v %v", req, err)
			}
			if _, err := os.Lstat(filepath.Join(e.run, filepath.Dir(bridge.FIFO))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("other boot made the dir: %v", err)
			}
			if out, err := e.cmd(e.work, "--serve", "x", "y").CombinedOutput(); err == nil || !strings.Contains(string(out), "at most a boot id") {
				t.Errorf("two arguments: %v %q", err, out)
			}
			// In its own boot it serves (serve checks the ready line).
			s := e.serve(hostBoot(t))
			s.stdin.Close()
			s.ended(t)
		})
	}
}

// vmchamp-open waits for a bridge on its way and says so after a second.
func TestOpenScriptWaits(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			// A long wait costs nothing: the bridge comes once it says it waits.
			if err := os.WriteFile(e.script, []byte(openScriptWaits(10, 10, 0)), 0o755); err != nil {
				t.Fatal(err)
			}
			c := e.cmd(e.work, e.work)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			c.Stdout, c.Stderr = w, w
			start := time.Now()
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			w.Close()
			said := make(chan string, 1)
			go func() {
				l, _ := bufio.NewReader(r).ReadString('\n')
				said <- l
			}()
			select {
			case l := <-said:
				if l != "waiting for the host (vmchamp start)…\n" {
					t.Fatalf("said %q", l)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("did not say it waits")
			}
			if d := time.Since(start); d < time.Second {
				t.Errorf("said it waits after %s, want a second", d)
			}
			s := e.serve()
			if err := c.Wait(); err != nil {
				t.Fatal(err)
			}
			if got := decode(t, s.next(t)); got != e.work {
				t.Errorf("got %q", got)
			}
			s.stdin.Close()
			s.ended(t)
			// Without one in time: no bridge, after the wait (here 1s).
			if err := os.WriteFile(e.script, []byte(openScriptWaits(1, 1, 0)), 0o755); err != nil {
				t.Fatal(err)
			}
			start = time.Now()
			if out, err := e.openWithin(20*time.Second, e.work); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there\n") {
				t.Errorf("after the end: %v %q", err, out)
			}
			if d := time.Since(start); d < time.Second {
				t.Errorf("gave up after %s, want about 1s", d)
			}
		})
	}
}

// The runtime dir must exist and be the user's; the vmchamp dir no symlink.
func TestOpenScriptServeRefuses(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			run := func(env ...string) (string, error) {
				c := e.cmd(e.work, "--serve")
				c.Env = append(slices.DeleteFunc(os.Environ(), func(s string) bool {
					return strings.HasPrefix(s, "XDG_RUNTIME_DIR=")
				}), env...)
				c.Stdin = strings.NewReader("")
				out, err := c.CombinedOutput()
				return string(out), err
			}
			if out, err := run(); err == nil || !strings.Contains(out, "XDG_RUNTIME_DIR is not set") {
				t.Errorf("unset: %v %q", err, out)
			}
			if out, err := run("XDG_RUNTIME_DIR=rel"); err == nil || !strings.Contains(out, "absolute") {
				t.Errorf("relative: %v %q", err, out)
			}
			if out, err := run("XDG_RUNTIME_DIR=" + filepath.Join(e.run, "nope")); err == nil || !strings.Contains(out, "not a directory of yours") {
				t.Errorf("missing: %v %q", err, out)
			}
			if os.Getuid() != 0 {
				if out, err := run("XDG_RUNTIME_DIR=/"); err == nil || !strings.Contains(out, "not a directory of yours") {
					t.Errorf("root's: %v %q", err, out)
				}
			}
			target := mkdir(t, filepath.Join(e.work, "elsewhere"))
			if err := os.Symlink(target, filepath.Join(e.run, filepath.Dir(bridge.FIFO))); err != nil {
				t.Fatal(err)
			}
			if out, err := run("XDG_RUNTIME_DIR=" + e.run); err == nil || !strings.Contains(out, "symlink") {
				t.Errorf("symlink: %v %q", err, out)
			}
			if ents, _ := os.ReadDir(target); len(ents) != 0 {
				t.Errorf("wrote through the symlink: %v", ents)
			}
		})
	}
}

// In a machine shutting down the helpers say so at once instead of
// waiting for a bridge that never comes.
func TestOpenScriptShutdown(t *testing.T) {
	linuxTools(t)
	// The fake systemctl before t.Parallel: see TestHelperHelp.
	bin := t.TempDir()
	fake := "#!/bin/sh\n[ \"$*\" = is-system-running ] && cat \"$FAKE_STATE\"\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			if err := os.WriteFile(e.script, []byte(openScriptWaits(30, 30, 0)), 0o755); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(t.TempDir(), "state")
			link := filepath.Join(filepath.Dir(e.script), "vmchamp-copy")
			if err := os.Symlink(e.script, link); err != nil {
				t.Fatal(err)
			}
			run := func(sys string, env ...string) (string, error) {
				t.Helper()
				os.WriteFile(state, []byte(sys+"\n"), 0o644)
				c := exec.Command(shell[0], slices.Concat(shell[1:], []string{link})...)
				c.Env = append(slices.DeleteFunc(os.Environ(), func(s string) bool {
					return strings.HasPrefix(s, "XDG_RUNTIME_DIR=") || strings.HasPrefix(s, "PATH=")
				}), append(env, "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_STATE="+state)...)
				c.Stdin = strings.NewReader("x")
				out, err := c.CombinedOutput()
				return string(out), err
			}
			if out, err := run("stopping"); err == nil || out != "error: the machine is shutting down\n" {
				t.Errorf("unset, stopping: %v %q", err, out)
			}
			if out, err := run("running"); err == nil || out != "error: XDG_RUNTIME_DIR is not set\n" {
				t.Errorf("unset, running: %v %q", err, out)
			}
			gone := "XDG_RUNTIME_DIR=" + filepath.Join(e.run, "gone")
			if out, err := run("stopping", gone); err == nil || out != "error: the machine is shutting down\n" {
				t.Errorf("gone, stopping: %v %q", err, out)
			}
			start := time.Now()
			if out, err := run("stopping", "XDG_RUNTIME_DIR="+e.run); err == nil || out != "error: the machine is shutting down\n" {
				t.Errorf("no bridge, stopping: %v %q", err, out)
			}
			// At once, not after the 30s wait (much slack for a busy host).
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("no bridge, stopping: took %s, want at once", d)
			}
			// Running, it waits (here 1s) and gives up.
			if err := os.WriteFile(e.script, []byte(openScriptWaits(1, 1, 0)), 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := run("running", "XDG_RUNTIME_DIR="+e.run); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there\n") {
				t.Errorf("no bridge, running: %v %q", err, out)
			}
		})
	}
}

// With the real bridge, vmchamp-open hears why the host could not open its path.
func TestOpenScriptWithBridge(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	e := newOpenEnv(t, []string{"sh"})
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("no editor on the host")
	})
	if out, err := e.open(e.work); err == nil || !strings.Contains(out, "error: no editor on the host") {
		t.Errorf("%v %q", err, out)
	}
	// Any path of the machine goes to the host, / too.
	if out, err := e.open("/"); err == nil || !strings.Contains(out, "error: no editor on the host") {
		t.Errorf("/: %v %q", err, out)
	}
}

// Editor commands ask for their editor; vmchamp-open offers a menu on a
// terminal, else leaves the choice to the host.
func TestOpenScriptEditors(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	e := newOpenEnv(t, []string{"sh"})
	// A terminal, for the menu: stdin is a pipe here.
	b, _ := os.ReadFile(e.script)
	tty := "[ -t 0 ] && [ -t 2 ]"
	if !strings.Contains(string(b), tty) {
		t.Fatalf("no %q in the script", tty)
	}
	menu := filepath.Join(filepath.Dir(e.script), "menu", "vmchamp-open")
	mkdir(t, filepath.Dir(menu))
	os.WriteFile(menu, []byte(strings.Replace(string(b), tty, "true", 1)), 0o755)
	for _, ed := range bridge.Editors {
		if err := os.Symlink(e.script, filepath.Join(filepath.Dir(e.script), ed.Command)); err != nil {
			t.Fatal(err)
		}
	}
	e.withBridge(func(want string) (bridge.Editor, string, []string, error) {
		if want == bridge.Menu {
			return bridge.Editor{}, "", []string{"zed", "vscode", bridge.NotFound + "cursor"}, nil
		}
		return bridge.Editor{}, "", nil, errors.New("want " + want + ".")
	})
	run := func(script, stdin string) string {
		t.Helper()
		c := exec.Command("sh", script, e.work)
		c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
		c.Stdin = strings.NewReader(stdin)
		out, _ := c.CombinedOutput()
		return string(out)
	}
	bin := filepath.Dir(e.script)
	for _, tc := range []struct{ script, stdin, want string }{
		{e.script, "", "error: want .\n"},
		{filepath.Join(bin, "vmchamp-code"), "", "error: want vscode.\n"},
		{filepath.Join(bin, "vmchamp-jetbrains"), "", "error: want jetbrains.\n"},
		{menu, "2\n", "  1) zed\n  2) vscode\n  3) cursor (not found on the host)\nOpen in which editor? [1] error: want vscode.\n"},
		{menu, "\n", "want zed.\n"},
		{menu, "vscode\n", "want vscode.\n"},
		// Not on the host, picked: the host says why it does not open.
		{menu, "3\n", "want cursor.\n"},
		{menu, "cursor\n", "want cursor.\n"},
		{menu, "-cursor\n", "error: -cursor: no such editor\n"},
		{menu, "9\n", "error: 9: no such editor\n"},
	} {
		if got := run(tc.script, tc.stdin); !strings.HasSuffix(got, tc.want) {
			t.Errorf("%s <%q: %q, want …%q", filepath.Base(tc.script), tc.stdin, got, tc.want)
		}
	}
}

// withBridge runs the real bridge against the script's --serve until the test ends.
func (e *openEnv) withBridge(editor func(string) (bridge.Editor, string, []string, error)) {
	t := e.t
	t.Helper()
	// The runtime dir comes from env, not the process env: tests run in parallel.
	env := []string{"env", "XDG_RUNTIME_DIR=" + e.run, "sh", e.script}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- bridge.Run(ctx, bridge.Config{
			SSH:     slices.Concat(env, []string{"--serve"}),
			Alias:   "m",
			Name:    "m_1",
			Editor:  editor,
			Running: func() (bool, error) { return true, nil }, Log: io.Discard,
			Forward:   e.forward,
			Fetch:     func(id string) []string { return slices.Concat(env, []string{"--copied", id}) },
			Clipboard: e.clipboard,
			Notice:    e.notice,
			NotifyOn:  e.notifyOn,
			Confirm:   e.confirm,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	fifo := filepath.Join(e.run, bridge.FIFO)
	for deadline := time.Now().Add(5 * time.Second); ; {
		if _, err := os.Stat(fifo); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("--serve did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// vmchamp-open prints the host's answer, if any, and leaves no FIFO behind.
func TestOpenScriptAnswer(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			bad := mkdir(t, filepath.Join(e.work, "bad"))
			silent := mkdir(t, filepath.Join(e.work, "silent"))
			e.answer = func(p string) error {
				switch p {
				case bad:
					return errors.New("no editor on the host:\x1b[31m install one")
				case silent:
					return errNoAnswer
				}
				return nil
			}
			// Waiting 1s, not testAnswerWait, for a host that does not answer.
			wait := "\naw=" + strconv.Itoa(testAnswerWait) + "\n"
			b, _ := os.ReadFile(e.script)
			if !strings.Contains(string(b), wait) {
				t.Fatalf("no %q in the script", wait)
			}
			os.WriteFile(e.script, []byte(strings.Replace(string(b), wait, "\naw=1\n", 1)), 0o755)
			s := e.serve()

			if out, err := e.open(e.work); err != nil {
				t.Errorf("ok: %v %q", err, out)
			}
			out, err := e.open(bad)
			if err == nil || !strings.Contains(out, "error: no editor on the host:[31m install one") || strings.Contains(out, "\x1b") {
				t.Errorf("err: %v %q", err, out)
			}
			start := time.Now()
			if out, err := e.open(silent); err != nil || out != "" {
				t.Errorf("no answer: %v %q", err, out)
			}
			if d := time.Since(start); d < time.Second {
				t.Errorf("no answer after %v, without waiting", d)
			}
			for range 3 {
				s.next(t)
			}
			if fifos, _ := filepath.Glob(filepath.Join(e.run, filepath.Dir(bridge.FIFO), "r.*")); len(fifos) > 0 {
				t.Errorf("left behind: %q", fifos)
			}
			// An answer for no one, or not of the form, changes nothing.
			s.stdin.Write([]byte(bridge.Answer("999999", nil) + bridge.Prefix + "done x ok\n" + bridge.Prefix + "done ../open ok\n"))
			if out, err := e.open(e.work); err != nil {
				t.Errorf("after stray answers: %v %q", err, out)
			}
			s.next(t)
		})
	}
}

// vmchamp-copy puts stdin into the host clipboard, reports refusals, leaves nothing behind.
func TestCopyScript(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) { testCopyScript(t, shell) })
	}
}

func testCopyScript(t *testing.T, shell []string) {
	e := newOpenEnv(t, shell)
	link := filepath.Join(filepath.Dir(e.script), "vmchamp-copy")
	if err := os.Symlink(e.script, link); err != nil {
		t.Fatal(err)
	}
	run := func(stdin io.Reader, args ...string) (string, error) {
		t.Helper()
		c := exec.Command(shell[0], slices.Concat(shell[1:], []string{link}, args)...)
		c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
		c.Stdin = stdin
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := run(strings.NewReader("x")); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there\n") {
		t.Errorf("without a bridge: %v %q", err, out)
	}

	clip := filepath.Join(t.TempDir(), "clip")
	e.clipboard = func() ([]string, bool, error) { return []string{"sh", "-c", `cat > "$0"`, clip}, false, nil }
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("no editor")
	})
	text := "ssh-ed25519 AAAA… max@shop\n'quotes' $HOME `x`\n"
	if out, err := run(strings.NewReader(text)); err != nil || out != "" {
		t.Errorf("copy: %v %q", err, out)
	}
	// Without the line end at its end: a paste never ends in Enter.
	if b, _ := os.ReadFile(clip); string(b) != strings.TrimSuffix(text, "\n") {
		t.Errorf("clipboard %q, want %q", b, strings.TrimSuffix(text, "\n"))
	}
	// Empty stdin: refused here, the host's clipboard keeps what it has.
	if err := os.WriteFile(clip, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(strings.NewReader("")); err == nil || out != "error: nothing to copy: stdin is empty\n" {
		t.Errorf("empty: %v %q", err, out)
	}
	if b, _ := os.ReadFile(clip); string(b) != "kept" {
		t.Errorf("empty: clipboard %q, want it unchanged", b)
	}
	if out, err := run(strings.NewReader("\xff\xfe")); err == nil || !strings.Contains(out, "error: that is not UTF-8 text") {
		t.Errorf("binary: %v %q", err, out)
	}
	big := strings.NewReader(strings.Repeat("x", bridge.MaxCopy+10))
	if out, err := run(big); err == nil || !strings.Contains(out, "error: too long: at most 1 MiB") {
		t.Errorf("too big: %v %q", err, out)
	}
	if out, err := run(strings.NewReader("x"), "file"); err == nil || out != "error: takes no arguments; pipe in what to copy\n  vmchamp-copy --help\n" {
		t.Errorf("argument: %v %q", err, out)
	}
	if out, err := run(nil, "--help"); err != nil || !strings.HasPrefix(out, "usage: ... | vmchamp-copy") {
		t.Errorf("--help: %v %q", err, out)
	}
	if left, _ := filepath.Glob(filepath.Join(e.run, filepath.Dir(bridge.FIFO), "c.*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
	// --copied reads only an id's file of the user's.
	for _, id := range []string{"", "x", "../open", "1 2"} {
		c := exec.Command("sh", e.script, "--copied", id)
		c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
		if _, err := c.CombinedOutput(); err == nil {
			t.Errorf("--copied %q: no error", id)
		}
	}
}

// TestForwardHelper is a fake ssh -L when FORWARD_HELPER is set: it listens on the last argument's host port.
func TestForwardHelper(t *testing.T) {
	if os.Getenv("FORWARD_HELPER") != "1" {
		return
	}
	f := strings.Split(os.Args[len(os.Args)-1], ":")
	ln, err := net.Listen("tcp", f[0]+":"+f[1])
	if err != nil {
		os.Exit(255)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			os.Exit(1)
		}
		c.Close()
	}
}

// vmchamp-forward completes forwarded host ports after --stop, else
// listening ports not yet forwarded or typed, with or without : in
// COMP_WORDBREAKS; never a word on stderr, bridge or not.
func TestForwardCompletion(t *testing.T) {
	linuxTools(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	comp := filepath.Join(dir, "completion")
	if err := os.WriteFile(comp, []byte(forwardCompletionText()), 0o644); err != nil {
		t.Fatal(err)
	}
	// A fake vmchamp-forward: --list prints FAKE_LIST or fails as without a bridge.
	fake := "#!/bin/sh\n[ \"$1\" = --list ] || exit 2\n" +
		"if [ -z \"${FAKE_LIST+x}\" ]; then echo 'error: not connected to the host; run vmchamp start there' >&2; exit 1; fi\n" +
		"printf '%s' \"$FAKE_LIST\"\n"
	if err := os.WriteFile(filepath.Join(dir, "vmchamp-forward"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Parallel() // only now: see TestHelperHelp

	listen := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	}
	l1, l2 := listen(), listen() // l1 is forwarded
	list := "5000:" + l1 + "\n4000:1234\n"
	complete := func(line, fwdList string, colon bool) []string {
		t.Helper()
		breaks := "\"'><=;|&(:"
		if !colon {
			breaks = "\"'><=;|&("
		}
		c := exec.Command("bash", "--norc", "--noprofile", "-c",
			`. "$1" && COMP_LINE=$2 && COMP_POINT=${#COMP_LINE} && COMP_WORDBREAKS=$3 && _vmchamp_forward && printf '%s\n' "${COMPREPLY[@]}"`,
			"bash", comp, line, breaks)
		c.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		if fwdList != "-" {
			c.Env = append(c.Env, "FAKE_LIST="+fwdList)
		}
		var stderr bytes.Buffer
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil || stderr.Len() > 0 {
			t.Errorf("%q: %v, stderr %q", line, err, stderr.String())
		}
		got := strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' })
		slices.Sort(got)
		return got
	}
	for _, tc := range []struct {
		line, list string // list "-": no bridge
		want       []string
	}{
		// Several: each with its target port; one alone: bare, as bash inserts it.
		{"vmchamp-forward --stop ", list, []string{"4000  (to the machine's port 1234)", "5000  (to the machine's port " + l1 + ")"}},
		{"vmchamp-forward --stop 4", list, []string{"4000"}},
		{"vmchamp-forward --stop 5000 ", list, []string{"4000"}},
		{"vmchamp-forward --stop ", "", nil},
		{"vmchamp-forward --stop ", "-", nil},
		{"vmchamp-forward --stop ", "junk\n1:x\n", nil},
		{"vmchamp-forward -", list, []string{"--help", "--list", "--stop"}},
		{"vmchamp-forward --stop -", list, nil},
		{"vmchamp-forward --list ", list, nil},
	} {
		if got := complete(tc.line, tc.list, true); !slices.Equal(got, tc.want) {
			t.Errorf("%q: %q, want %q", tc.line, got, tc.want)
		}
	}
	for _, tc := range []struct {
		line, list string
		colon      bool
		has, hasnt []string
	}{
		{"vmchamp-forward ", list, true, []string{l2}, []string{l1}},
		{"vmchamp-forward " + l2[:1], list, true, []string{l2}, []string{l1}},
		// Without a bridge: the ports, none known to be forwarded.
		{"vmchamp-forward ", "-", true, []string{l1, l2}, nil},
		// On the line already.
		{"vmchamp-forward 9000:" + l2 + " ", list, true, nil, []string{l1, l2}},
		{"vmchamp-forward " + l2 + " ", list, true, nil, []string{l1, l2}},
		// After hostport: bash completes after the colon or the whole word.
		{"vmchamp-forward 9000:", list, true, []string{l2}, []string{l1, "9000:" + l2}},
		{"vmchamp-forward 9000:", list, false, []string{"9000:" + l2}, []string{l2, "9000:" + l1}},
	} {
		got := complete(tc.line, tc.list, tc.colon)
		for _, w := range tc.has {
			if !slices.Contains(got, w) {
				t.Errorf("%q (colon %v): %q, want %q in it", tc.line, tc.colon, got, w)
			}
		}
		for _, w := range tc.hasnt {
			if slices.Contains(got, w) {
				t.Errorf("%q (colon %v): %q, want no %q", tc.line, tc.colon, got, w)
			}
		}
		for _, w := range got {
			if n, err := strconv.Atoi(strings.TrimPrefix(w, "9000:")); err != nil || (!strings.Contains(tc.line, ":") && n < bridge.MinHostPort) {
				t.Errorf("%q: offers %q", tc.line, w)
			}
		}
	}
}

// The completion misses no port while other sockets come and go: the lines
// of /proc/net/tcp move then. (Read line by line it missed one in five.)
func TestForwardCompletionBusy(t *testing.T) {
	linuxTools(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	comp := filepath.Join(dir, "completion")
	if err := os.WriteFile(comp, []byte(forwardCompletionText()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vmchamp-forward"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			var ls []net.Listener
			for range 10 {
				if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
					ls = append(ls, l)
				}
			}
			time.Sleep(time.Millisecond)
			for _, l := range ls {
				l.Close()
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	for i := range 25 {
		c := exec.Command("bash", "--norc", "--noprofile", "-c",
			`. "$1" && COMP_LINE="vmchamp-forward " && COMP_POINT=${#COMP_LINE} && COMP_WORDBREAKS=: && _vmchamp_forward && printf '%s\n' "${COMPREPLY[@]}"`, "bash", comp)
		c.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := c.CombinedOutput()
		if err != nil || !slices.Contains(strings.Fields(string(out)), port) {
			t.Fatalf("try %d: %v, port %s is not in %q", i+1, err, port, out)
		}
	}
}

// vmchamp-forward forwards, lists, stops and reports host refusals.
func TestForwardScript(t *testing.T) {
	linuxTools(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) { testForwardScript(t, shell) })
	}
}

func testForwardScript(t *testing.T, shell []string) {
	e := newOpenEnv(t, shell)
	link := filepath.Join(filepath.Dir(e.script), "vmchamp-forward")
	if err := os.Symlink(e.script, link); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		c := exec.Command(shell[0], slices.Concat(shell[1:], []string{link}, args)...)
		c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := run("3000"); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there") {
		t.Errorf("without a bridge: %v %q", err, out)
	}
	if out, err := run("--list"); err == nil || !strings.Contains(out, "error: not connected to the host; run vmchamp start there") {
		t.Errorf("--list without a bridge: %v %q", err, out)
	}

	e.forward = func(spec string) []string {
		return []string{"env", "FORWARD_HELPER=1", os.Args[0], "-test.run=^TestForwardHelper$", "--", spec}
	}
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("no editor")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	ht := strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)
	listening := func() bool {
		c, err := net.Dial("tcp", "127.0.0.1:"+h)
		if err == nil {
			c.Close()
		}
		return err == nil
	}

	// More free host ports.
	free := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	}
	h2, h3 := free(), free()
	up := func(h string) bool {
		c, err := net.Dial("tcp", "127.0.0.1:"+h)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	for _, tc := range []struct {
		args []string
		want string // the output; an error if it starts with "error: "
	}{
		// The URL the host's browser opens it at: the name a DNS label.
		{[]string{h + ":3000"}, "http://m-1.localhost:" + h + " · port 3000\n"},
		{[]string{h + ":3000"}, "http://m-1.localhost:" + h + " · port 3000\n"},
		{[]string{"--list"}, h + ":3000\n"},
		{nil, "http://m-1.localhost:" + h + " · port 3000\n"},
		// Kept for a host service.
		{[]string{"11434:3000"}, "error: localhost:11434 is reserved for Ollama on the host; give another as HOSTPORT:3000\n"},
		{[]string{ht + ":3000"}, "error: localhost:" + ht + " is taken on the host\n"},
		{[]string{h + ":4000"}, "error: localhost:" + h + " already forwards port 3000; vmchamp-forward --stop " + h + " first\n"},
		// All or none: h2 stays free.
		{[]string{h2 + ":5000", ht + ":6000"}, "error: localhost:" + ht + " is taken on the host · nothing changed\n"},
		{[]string{h2 + ":5000", "80", "x:1", h2}, "error: 80: host port below 1024; give one as HOSTPORT:80; x: not a port (1-65535); " + h2 + ": host port given twice · nothing changed\n"},
		{[]string{"80"}, "error: 80: host port below 1024"},
		{[]string{"0"}, "error: 0: not a port"},
		{[]string{"080"}, "error: 080: not a port"},
		{[]string{"65536"}, "error: 65536: not a port"},
		{[]string{"x y"}, "error: x y: not a port"},
		{[]string{h2 + ":0"}, "error: " + h2 + ":0: 0 is not a port"},
		{[]string{h2 + ":"}, "error: " + h2 + ":: no port of the machine after the colon"},
		{[]string{":80"}, "error: :80: no host port before the colon"},
		{[]string{"--stop"}, "error: --stop takes host ports\n  vmchamp-forward --help\n"},
		{[]string{"--stop", "80", "x"}, "error: 80: host port below 1024; x: not a port (1-65535) · nothing changed\n"},
		{[]string{"--list", "x"}, "error: --list takes no arguments\n  vmchamp-forward --help\n"},
		{[]string{"-x"}, "error: unknown option -x\n  vmchamp-forward --help\n"},
		{[]string{"1:2", "3:4", "5:6", "7:8", "9:10", "11:12", "13:14", "15:16", "17:18", "19:20", "21:22", "23:24", "25:26", "27:28", "29:30", "31:32",
			"33:34", "35:36", "37:38", "39:40", "41:42", "43:44", "45:46", "47:48", "49:50", "51:52", "53:54", "55:56", "57:58", "59:60", "61:62", "63:64", "65:66"},
			"error: at most 32 ports at once"},
	} {
		out, err := run(tc.args...)
		isErr := strings.HasPrefix(tc.want, "error: ")
		if isErr != (err != nil) || !strings.Contains(out, tc.want) || (!isErr && out != tc.want) {
			t.Errorf("%q: %v %q, want %q", tc.args, err, out, tc.want)
		}
	}
	if !listening() {
		t.Errorf("localhost:%s not forwarded", h)
	}
	if up(h2) {
		t.Errorf("localhost:%s forwarded, though its request failed", h2)
	}
	// The existing one plus two new; listed by host port.
	if out, err := run(h+":3000", h2+":5000", h3); err != nil || out != "http://m-1.localhost:"+h+" · port 3000\nhttp://m-1.localhost:"+h2+" · port 5000\nhttp://m-1.localhost:"+h3+" · port "+h3+"\n" {
		t.Errorf("three: %v %q", err, out)
	}
	if !up(h2) || !up(h3) {
		t.Errorf("localhost:%s or :%s not forwarded", h2, h3)
	}
	hs := []string{h, h2, h3}
	slices.SortFunc(hs, func(a, b string) int { x, _ := strconv.Atoi(a); y, _ := strconv.Atoi(b); return x - y })
	want := map[string]string{h: "3000", h2: "5000", h3: h3}
	var wantList string
	for _, x := range hs {
		wantList += x + ":" + want[x] + "\n"
	}
	if out, err := run("--list"); err != nil || out != wantList {
		t.Errorf("--list: %v %q, want %q", err, out, wantList)
	}
	// --stop of one not forwarded stops none.
	if out, err := run("--stop", h2, ht); err == nil || !strings.Contains(out, "localhost:"+ht+" is not forwarded · nothing changed") {
		t.Errorf("--stop with one not forwarded: %v %q", err, out)
	}
	if !up(h2) {
		t.Errorf("localhost:%s stopped, though its request failed", h2)
	}
	if out, err := run("--stop", h2, h3); err != nil || out != "" {
		t.Errorf("--stop two: %v %q", err, out)
	}
	if up(h2) || up(h3) {
		t.Errorf("localhost:%s or :%s still forwarded after --stop", h2, h3)
	}
	if out, err := run("--stop", h); err != nil || out != "" {
		t.Errorf("--stop: %v %q", err, out)
	}
	if listening() {
		t.Errorf("localhost:%s still forwarded after --stop", h)
	}
	if out, err := run("--stop", h); err == nil || !strings.Contains(out, "is not forwarded") {
		t.Errorf("--stop again: %v %q", err, out)
	}
	if out, err := run(); err != nil || out != "no ports forwarded\n" {
		t.Errorf("list: %v %q", err, out)
	}
	if out, err := run("--list"); err != nil || out != "" {
		t.Errorf("--list of none: %v %q", err, out)
	}
	if out, err := run("--help"); err != nil || !strings.HasPrefix(out, "usage: vmchamp-forward") {
		t.Errorf("--help: %v %q", err, out)
	}
}

// The helpers' --help follows the help page style, within 72 columns, no placeholders left.
func TestHelperHelp(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "vmchamp-open")
	if err := os.WriteFile(script, []byte(openScriptText()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{ForwardCommand, CopyCommand, NotifyCommand} {
		if err := os.Symlink("vmchamp-open", filepath.Join(dir, filepath.Base(c))); err != nil {
			t.Fatal(err)
		}
	}
	// Parallel only now: a script written while another test forks is ETXTBSY until that child execs.
	t.Parallel()
	for _, tc := range []struct {
		cmd, usage string
		details    []string
	}{
		{OpenCommand, "usage: vmchamp-open [--] [path]\n\nOpens path in an editor on the host",
			[]string{"VMCHAMP_EDITOR", "vmchamp-code       vscode", "upload_binary_over_ssh", "JetBrains Gateway"}},
		{ForwardCommand, "usage: vmchamp-forward [hostport:]port...\n       vmchamp-forward --stop hostport...\n       vmchamp-forward [--list]\n\nForwards each port",
			[]string{"http://NAME.localhost:hostport", "all or none", "15432:5432", "The reserved ports:\n\n  1080  SOCKS proxy ", "11434 Ollama\n", "vmchamp status"}},
		{CopyCommand, "usage: ... | vmchamp-copy\n\nPuts its stdin into the host's clipboard: UTF-8 text of at most\n1 MiB.",
			[]string{"U+202E", "U+3164", "3 at once", "every 5 seconds", "clipboard=quiet turns the", "clipboard=no turns copying off", "wl-copy, xclip, xsel or pbcopy"}},
		{NotifyCommand, "usage: vmchamp-notify [--title LABEL] [--popup] [--] TEXT...\n       vmchamp-notify [--title LABEL] [--popup] -\n       vmchamp-notify --test [--popup] [TEXT...]\n\nShows TEXT",
			[]string{"200 characters", "5 at once", "one every 5 seconds", "D-Bus", "OSC 777", "exits 0", "notify=no", "first 4 KiB", "what comes in 5 s"}},
	} {
		name := filepath.Base(tc.cmd)
		for _, h := range []string{"--help", "-h"} {
			out, err := exec.Command(filepath.Join(dir, name), h).CombinedOutput()
			if err != nil {
				t.Fatalf("%s %s: %v %s", name, h, err, out)
			}
			text := string(out)
			if !strings.HasPrefix(text, tc.usage) {
				t.Errorf("%s %s does not start with %q:\n%s", name, h, tc.usage, text)
			}
			opts := strings.Index(text, "\n\nOptions:\n")
			ex := strings.Index(text, "\n\nExamples:\n  ")
			if opts < 0 || ex < opts || !strings.Contains(text[opts:ex], "\n  -h, --help  show this help") {
				t.Errorf("%s %s: no Options with -h, --help before Examples:\n%s", name, h, text)
				continue
			}
			examples, _, _ := strings.Cut(text[ex+len("\n\nExamples:\n"):], "\n\n")
			for _, l := range strings.Split(examples, "\n") {
				if !strings.Contains(l, "vmchamp-") {
					t.Errorf("%s: example %q is not of a helper", name, l)
				}
			}
			for _, d := range tc.details {
				if !strings.Contains(text, d) {
					t.Errorf("%s %s: no %q", name, h, d)
				}
			}
			for _, l := range strings.Split(text, "\n") {
				if len([]rune(l)) > 72 {
					t.Errorf("%s %s: over 72 columns: %q", name, h, l)
				}
			}
			if strings.Contains(text, "@") || strings.Contains(strings.ToLower(text), "human") {
				t.Errorf("%s %s: a placeholder or human left:\n%s", name, h, text)
			}
			if !strings.Contains(text, "\nThe host must run the machine with vmchamp start") {
				t.Errorf("%s %s: does not say what the host must do", name, h)
			}
		}
	}
}
