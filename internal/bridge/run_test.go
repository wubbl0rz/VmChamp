package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// testBoot is the boot id of the fake machine.
const testBoot = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"

// readyLine is --serve's ready line in it.
const readyLine = Prefix + "ready " + testBoot

// The test binary doubles as fake ssh, fake editor and lock holder when
// BRIDGE_HELPER is set: an argument starting with ssh:// makes it the
// editor, which writes its argv to a file in $BRIDGE_OUT; otherwise the
// first argument names what to do.
func TestMain(m *testing.M) {
	if os.Getenv("BRIDGE_HELPER") != "1" {
		os.Exit(m.Run())
	}
	args := os.Args[1:]
	out := os.Getenv("BRIDGE_OUT")
	if len(args) > 0 && strings.HasPrefix(args[0], "ssh://") {
		name := filepath.Join(out, fmt.Sprintf("editor-%d", os.Getpid()))
		os.WriteFile(name+".tmp", []byte(strings.Join(os.Args, "\n")), 0o600)
		os.Rename(name+".tmp", name)
		os.Exit(0)
	}
	switch args[0] {
	case "serve":
		w := os.Stdout
		fmt.Fprintln(w, "Welcome! (noise from a .bashrc)")
		fmt.Fprintln(w, readyLine)
		fmt.Fprintln(w, open("/work/a b#1.txt"))
		fmt.Fprintln(w, open("/work/../x"))
		fmt.Fprintln(w, Prefix+"open !!!")
		// A line longer than MaxLine, in pieces, whose tail looks like a
		// request: dropped whole.
		fmt.Fprint(w, strings.Repeat("x", MaxLine-10))
		time.Sleep(50 * time.Millisecond)
		fmt.Fprint(w, strings.Repeat("y", 100))
		time.Sleep(50 * time.Millisecond)
		fmt.Fprintln(w, open("/work/evil"))
		fmt.Fprintln(w, open("/home/u/ok"))
		fmt.Fprint(os.Stderr, "\x1b[31mred\x1b[0m warning\n")
		fmt.Fprint(w, open("/work/unterminated"))
		os.Exit(0)
	case "flood":
		fmt.Println(readyLine)
		for i := range 10 {
			fmt.Println(open(fmt.Sprintf("/work/f%d", i)))
		}
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "readyexit":
		// Ready, then ends its stdout after BRIDGE_HOLD.
		fmt.Println(readyLine)
		d, _ := time.ParseDuration(os.Getenv("BRIDGE_HOLD"))
		time.Sleep(d)
		os.Stdout.Close()
		os.Exit(0)
	case "exit":
		f, _ := os.CreateTemp(out, "start-")
		f.Close()
		os.Exit(1)
	case "answer":
		// Three requests with ids, then the answers to a file.
		fmt.Println(readyLine)
		fmt.Println(open("/work/ok") + " 7")
		fmt.Println(open("/work/../x") + " 8")
		fmt.Println(open("/work/ask") + " 9 " + Ask)
		sc := bufio.NewScanner(os.Stdin)
		var got []string
		for len(got) < 3 && sc.Scan() {
			got = append(got, sc.Text())
		}
		os.WriteFile(filepath.Join(out, "answers"), []byte(strings.Join(got, "\n")), 0o600)
		os.Exit(0)
	case "forwarding":
		// The forward requests of BRIDGE_REQS, one per line, then the
		// answers to a file.
		fmt.Println(readyLine)
		reqs := strings.Split(os.Getenv("BRIDGE_REQS"), "\n")
		sc := bufio.NewScanner(os.Stdin)
		var got []string
		for _, r := range reqs {
			fmt.Println(Prefix + r)
			if !sc.Scan() {
				break
			}
			got = append(got, sc.Text())
		}
		os.WriteFile(filepath.Join(out, "answers"), []byte(strings.Join(got, "\n")), 0o600)
		os.Exit(0)
	case "fetch":
		// A fake vmchamp-open --copied: what BRIDGE_COPY_<id> holds, or
		// fails without one.
		// "max" and "big": MaxCopy bytes, and one more (too big for the
		// environment).
		v, ok := os.LookupEnv("BRIDGE_COPY_" + args[1])
		switch {
		case !ok:
			os.Exit(1)
		case v == "max":
			v = strings.Repeat("y", MaxCopy)
		case v == "big":
			v = strings.Repeat("x", MaxCopy+1)
		case v == "slow":
			time.Sleep(time.Minute)
		}
		os.Stdout.WriteString(v)
		os.Exit(0)
	case "clip":
		// A fake clipboard command: stdin to the file clip-<n>.
		b, _ := io.ReadAll(os.Stdin)
		f, _ := os.CreateTemp(out, "clip-")
		f.Write(b)
		f.Close()
		os.Exit(0)
	case "slowclip":
		// A clipboard command that hangs.
		time.Sleep(time.Minute)
		os.Exit(0)
	case "fwd":
		// A fake ssh -L: listens on the host port of args[1] until killed.
		f := strings.Split(args[1], ":")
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
	case "boot":
		// A fake --serve [boot] of a machine that reboots: its boot is
		// BRIDGE_BOOTS' n-th field in the n-th session (the last one
		// from then on); one that differs from the boot passed is
		// "rebooted", else ready, asks to open /work/x and ends a moment
		// later (the ssh drops). Non-empty BRIDGE_IGNORE: ready also
		// then. The argv to argv-<n>.
		f, _ := os.CreateTemp(out, "session-")
		f.Close()
		n, _ := filepath.Glob(filepath.Join(out, "session-*"))
		os.WriteFile(filepath.Join(out, fmt.Sprintf("argv-%d", len(n))), []byte(strings.Join(args, " ")), 0o600)
		boots := strings.Fields(os.Getenv("BRIDGE_BOOTS"))
		boot := boots[min(len(n), len(boots))-1]
		if len(args) > 1 && args[1] != boot && os.Getenv("BRIDGE_IGNORE") == "" {
			fmt.Println(Prefix + "rebooted " + boot)
			os.Exit(0)
		}
		fmt.Println(Prefix + "ready " + boot)
		fmt.Println(open("/work/x"))
		time.Sleep(100 * time.Millisecond)
		os.Exit(0)
	case "noread":
		// Asks for many answers, reads none of them, then asks to open
		// /work/after and waits to be killed.
		fmt.Println(readyLine)
		for i := range 20000 {
			fmt.Printf("%sforwards %d\n", Prefix, i+1)
		}
		fmt.Println(open("/work/after"))
		time.Sleep(time.Minute)
		os.Exit(0)
	case "forge":
		// A session that serves, in which some process of the machine
		// says it rebooted: "rebooted <other>" and "ready <other>"
		// (BRIDGE_OTHER), then asks to open /work/after.
		fmt.Println(readyLine)
		other := os.Getenv("BRIDGE_OTHER")
		fmt.Println(Prefix + "rebooted " + other)
		fmt.Println(Prefix + "ready " + other)
		fmt.Println(open("/work/after"))
		time.Sleep(200 * time.Millisecond)
		os.Exit(0)
	case "forgefirst":
		// Some process wrote "ready <BRIDGE_OTHER>" before --serve's
		// own ready. The argv to argv-<n>.
		f, _ := os.CreateTemp(out, "session-")
		f.Close()
		n, _ := filepath.Glob(filepath.Join(out, "session-*"))
		os.WriteFile(filepath.Join(out, fmt.Sprintf("argv-%d", len(n))), []byte(strings.Join(args, " ")), 0o600)
		fmt.Println(Prefix + "ready " + os.Getenv("BRIDGE_OTHER"))
		fmt.Println(readyLine)
		time.Sleep(100 * time.Millisecond)
		os.Exit(0)
	case "stdin":
		fmt.Println(readyLine)
		io.Copy(io.Discard, os.Stdin)
		os.WriteFile(filepath.Join(out, "eof"), nil, 0o600)
		os.Exit(0)
	case "lock", "lockhang":
		if args[0] == "lockhang" {
			signal.Ignore(syscall.SIGTERM)
		}
		_, ok, err := Lock(args[1])
		if err != nil || !ok {
			fmt.Println("not locked", err)
			os.Exit(1)
		}
		fmt.Println("locked")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(3)
}

// helper sets up the helper mode for the children of the test and returns
// the test binary and its output directory.
func helper(t *testing.T) (exe, out string) {
	t.Helper()
	exe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	out = t.TempDir()
	t.Setenv("BRIDGE_HELPER", "1")
	t.Setenv("BRIDGE_OUT", out)
	return exe, out
}

// editorURLs waits until n editors wrote their argv (and a bit longer, for
// any more) and returns the URLs they got, sorted.
func editorURLs(t *testing.T, out string, n int) []string {
	t.Helper()
	read := func() []string {
		names, _ := filepath.Glob(filepath.Join(out, "editor-*[0-9]"))
		var urls []string
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			argv := strings.Split(string(b), "\n")
			if len(argv) != 2 {
				t.Fatalf("editor argv %q", argv)
			}
			urls = append(urls, argv[1])
		}
		sort.Strings(urls)
		return urls
	}
	for deadline := time.Now().Add(5 * time.Second); len(read()) < n && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	return read()
}

// waitEditors waits until every editor that Run logged it started wrote
// its argv to out. They outlive Run: one still writing when the test
// ends breaks the removal of its TempDir.
func waitEditors(t *testing.T, out string, log *syncBuf) {
	t.Helper()
	n := strings.Count(log.String(), " opened \"")
	var names []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if names, _ = filepath.Glob(filepath.Join(out, "editor-*[0-9]")); len(names) >= n {
			return
		}
	}
	t.Errorf("%d editors wrote their argv, %d started:\n%s", len(names), n, log.String())
}

// syncBuf is a log for Run, read while Run writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunServe(t *testing.T) {
	exe, out := helper(t)
	var log syncBuf
	err := Run(context.Background(), Config{
		SSH: []string{exe, "serve"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return false, nil }, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	urls := editorURLs(t, out, 2)
	want := []string{"ssh://m/home/u/ok", "ssh://m/work/a%20b%231.txt"}
	if strings.Join(urls, " ") != strings.Join(want, " ") {
		t.Errorf("editor got %q, want %q\nlog:\n%s", urls, want, log.String())
	}
	l := log.String()
	for _, s := range []string{"connected to the machine", "not clean", "bad base64", "longer than 4096", `"\x1b[31mred\x1b[0m warning"`, "machine gone"} {
		if !strings.Contains(l, s) {
			t.Errorf("log lacks %q:\n%s", s, l)
		}
	}
	if strings.Contains(l, "\x1b") {
		t.Errorf("raw ESC in the log:\n%q", l)
	}
	if strings.Contains(l, "Welcome") {
		t.Errorf("noise in the log:\n%s", l)
	}
}

func TestRunRateLimit(t *testing.T) {
	exe, out := helper(t)
	var log syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- Run(ctx, Config{
			SSH: []string{exe, "flood"}, Alias: "m", Editor: zedAt(exe),
			Running: func() (bool, error) { return true, nil }, Log: &log,
		})
	}()
	urls := editorURLs(t, out, openBurst)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(urls) != openBurst {
		t.Errorf("%d editors, want %d: %q", len(urls), openBurst, urls)
	}
	if n := strings.Count(log.String(), "too many requests"); n != 10-openBurst {
		t.Errorf("%d dropped, want %d:\n%s", n, 10-openBurst, log.String())
	}
}

func TestRunReconnect(t *testing.T) {
	exe, out := helper(t)
	defer func(a, b time.Duration) { backoffMin, backoffMax = a, b }(backoffMin, backoffMax)
	backoffMin, backoffMax = 10*time.Millisecond, 40*time.Millisecond
	alive := 3
	var log syncBuf
	err := Run(context.Background(), Config{
		SSH: []string{exe, "exit"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { alive--; return alive >= 0, nil }, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	starts, _ := filepath.Glob(filepath.Join(out, "start-*"))
	if len(starts) != 4 {
		t.Errorf("%d ssh starts, want 4\n%s", len(starts), log.String())
	}
	for _, s := range []string{"in 10ms", "in 20ms", "in 40ms"} {
		if !strings.Contains(log.String(), "reconnecting "+s) {
			t.Errorf("log lacks reconnecting %s:\n%s", s, log.String())
		}
	}
}

// A reboot inside ends Run with ErrRebooted: a session in a new boot
// serves nothing, whether --serve says "rebooted" or (ignoring the boot
// passed) "ready" in another boot. A machine that stopped answering in
// between does not reset the backoff, else a quiet sshd after each short
// session would make the bridge reconnect at once (audit B6).
func TestRunReboot(t *testing.T) {
	const other = "11111111-2222-3333-4444-555555555555"
	defer func(a, b, p time.Duration) { backoffMin, backoffMax, answerPoll = a, b, p }(backoffMin, backoffMax, answerPoll)
	backoffMin, backoffMax, answerPoll = 10*time.Millisecond, 40*time.Millisecond, time.Millisecond
	for _, tc := range []struct {
		name, boots, ignore string
		sessions            int
	}{
		{"rebooted", testBoot + " " + testBoot + " " + other, "", 3},
		{"ready in another boot", testBoot + " " + other, "1", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, out := helper(t)
			t.Setenv("BRIDGE_BOOTS", tc.boots)
			t.Setenv("BRIDGE_IGNORE", tc.ignore)
			var log syncBuf
			var ready []bool
			answers := 0
			err := Run(context.Background(), Config{
				SSH: []string{exe, "boot"}, Alias: "m", Editor: zedAt(exe),
				Running: func() (bool, error) { return true, nil },
				// Not at first after each session: rebooting.
				Answers: func() bool { answers++; return answers%3 == 0 },
				Log:     &log, Ready: func(r bool) { ready = append(ready, r) },
			})
			if !errors.Is(err, ErrRebooted) {
				t.Fatalf("Run: %v\n%s", err, log.String())
			}
			l := log.String()
			for _, s := range []string{"machine does not answer, waiting", "machine answers again", "reconnecting in 10ms", "rebooted inside (boot 11111111, was 0f1e2d3c)"} {
				if !strings.Contains(l, s) {
					t.Errorf("log lacks %q:\n%s", s, l)
				}
			}
			if tc.sessions > 2 && !strings.Contains(l, "reconnecting in 20ms") {
				t.Errorf("backoff started over after a time without answer:\n%s", l)
			}
			n, _ := filepath.Glob(filepath.Join(out, "session-*"))
			if len(n) != tc.sessions {
				t.Errorf("%d sessions, want %d:\n%s", len(n), tc.sessions, l)
			}
			for i := 1; i <= len(n); i++ {
				b, _ := os.ReadFile(filepath.Join(out, fmt.Sprintf("argv-%d", i)))
				want := "boot"
				if i > 1 {
					want += " " + testBoot
				}
				if string(b) != want {
					t.Errorf("session %d: argv %q, want %q", i, b, want)
				}
			}
			want := strings.Repeat("true false ", tc.sessions-1)
			if got := strings.Trim(fmt.Sprint(ready), "[]") + " "; got != want {
				t.Errorf("Ready got %s, want %s", got, want)
			}
			// Only the sessions in the first boot opened /work/x.
			if urls := editorURLs(t, out, tc.sessions-1); len(urls) != tc.sessions-1 {
				t.Errorf("editor got %q", urls)
			}
		})
	}
}

// A machine that runs but does not answer for AnswerWait ends Run with
// ErrNoAnswer.
func TestRunNoAnswer(t *testing.T) {
	exe, _ := helper(t)
	defer func(w, p time.Duration) { AnswerWait, answerPoll = w, p }(AnswerWait, answerPoll)
	AnswerWait, answerPoll = 50*time.Millisecond, time.Millisecond
	var log syncBuf
	err := Run(context.Background(), Config{
		SSH: []string{exe, "exit"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return true, nil }, Answers: func() bool { return false }, Log: &log,
	})
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(log.String(), "did not answer for 50ms") {
		t.Errorf("Run: %v\n%s", err, log.String())
	}
}

// An unknown machine state (engine timeout or error) is not "stopped":
// Run asks again with backoff and follows the engine once it answers;
// only StateWait of not knowing ends it, with ErrNoState. "e": error,
// "r": running, "s": stopped. The ssh session ends at once each time.
func TestRunStateUnknown(t *testing.T) {
	defer func(a, b, p, w, m time.Duration) {
		backoffMin, backoffMax, answerPoll, StateWait, stateRetryMax = a, b, p, w, m
	}(backoffMin, backoffMax, answerPoll, StateWait, stateRetryMax)
	backoffMin, backoffMax, answerPoll, stateRetryMax = time.Millisecond, time.Millisecond, time.Millisecond, 4*time.Millisecond
	errTimeout := errors.New("context deadline exceeded")
	for _, tc := range []struct {
		name, states string
		wait         time.Duration // StateWait
		err          error
		sessions     int
		log          []string
	}{
		{"unknown, then runs, then stopped", "eeerrs", time.Second, nil, 3, []string{"machine state not known (context deadline exceeded), asking again", "machine state known again after", "machine gone, bridge ends"}},
		{"unknown, then stopped", "eeees", time.Second, nil, 1, []string{"machine state not known", "machine gone, bridge ends"}},
		{"runs, unknown, runs, stopped", "reers", time.Second, nil, 3, []string{"machine state not known", "known again", "machine gone"}},
		{"unknown for StateWait", "e", 30 * time.Millisecond, ErrNoState, 1, []string{"machine state not known for 30ms, bridge ends"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			StateWait = tc.wait
			exe, out := helper(t)
			var log syncBuf
			var mu sync.Mutex
			asked := 0
			err := Run(context.Background(), Config{
				SSH: []string{exe, "exit"}, Alias: "m", Editor: zedAt(exe),
				Running: func() (bool, error) {
					mu.Lock()
					defer mu.Unlock()
					c := tc.states[min(asked, len(tc.states)-1)]
					asked++
					switch c {
					case 'e':
						return false, errTimeout
					case 'r':
						return true, nil
					}
					return false, nil
				},
				Log: &log,
			})
			if (tc.err == nil && err != nil) || !errors.Is(err, tc.err) {
				t.Fatalf("Run: %v, want %v\n%s", err, tc.err, log.String())
			}
			l := log.String()
			for _, want := range tc.log {
				if !strings.Contains(l, want) {
					t.Errorf("log lacks %q:\n%s", want, l)
				}
			}
			if n, _ := filepath.Glob(filepath.Join(out, "start-*")); len(n) != tc.sessions {
				t.Errorf("%d sessions, want %d:\n%s", len(n), tc.sessions, l)
			}
			// Said once per time it was not known, not on every ask.
			if n := strings.Count(l, "machine state not known ("); n > strings.Count(tc.states, "re")+1 {
				t.Errorf("said %d times:\n%s", n, l)
			}
		})
	}
}

// The ssh's stdin stays open while the bridge runs, and the bridge ends
// with ctx.
func TestRunStdinOpen(t *testing.T) {
	exe, out := helper(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- Run(ctx, Config{
			SSH: []string{exe, "stdin"}, Alias: "m", Editor: zedAt(exe),
			Running: func() (bool, error) { return true, nil }, Log: io.Discard,
		})
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(out, "eof")); err == nil {
		t.Error("ssh got EOF on stdin while the bridge runs")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end with ctx")
	}
}

// zedAt is a lookup that finds Zed at prog.
func zedAt(prog string) func(string) (Editor, string, []string, error) {
	return func(string) (Editor, string, []string, error) { return Zed, prog, nil, nil }
}

// Every request with an id gets its answer: ok, or why not.
func TestRunAnswers(t *testing.T) {
	exe, out := helper(t)
	for _, tc := range []struct {
		find func(string) (Editor, string, []string, error)
		want []string // the answers, decoded
	}{
		{zedAt(exe), []string{"7 ok", "8 err path is not clean", "9 ok"}},
		{func(string) (Editor, string, []string, error) {
			return Editor{}, "", nil, errors.New("no editor on the host")
		}, []string{"7 err no editor", "8 err path is not clean", "9 err no editor"}},
		// Request 9 asks: only it gets a choice.
		{func(want string) (Editor, string, []string, error) {
			if want == Ask {
				return Editor{}, "", []string{"zed", "vscode"}, nil
			}
			return Zed, exe, nil, nil
		}, []string{"7 ok", "8 err path is not clean", "9 choose zed vscode"}},
	} {
		os.Remove(filepath.Join(out, "answers"))
		err := Run(context.Background(), Config{
			SSH: []string{exe, "answer"}, Alias: "m", Editor: tc.find,
			Running: func() (bool, error) { return false, nil }, Log: io.Discard,
		})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(out, "answers"))
		lines := strings.Split(string(b), "\n")
		if len(lines) != len(tc.want) {
			t.Fatalf("answers %q, want %q", lines, tc.want)
		}
		for i, l := range lines {
			l, ok := strings.CutPrefix(l, Prefix+"done ")
			id, rest, _ := strings.Cut(l, " ")
			if enc, isErr := strings.CutPrefix(rest, "err "); isErr {
				msg, _ := base64.StdEncoding.DecodeString(enc)
				rest = "err " + string(msg)
			}
			if got := id + " " + rest; !ok || !strings.HasPrefix(got, tc.want[i]) {
				t.Errorf("answer %d: %q, want %q…", i, got, tc.want[i])
			}
		}
	}
	// The editors of the three ok answers still write into out after Run
	// has ended: wait for them, or the TempDir cleanup meets a new file.
	if urls := editorURLs(t, out, 3); len(urls) != 3 {
		t.Errorf("editors started: %q, want 3", urls)
	}
}

// freePorts are n free, not kept localhost ports (hostPortFree), below
// the kernel's ephemeral range (Linux 32768+, macOS 49152+), so no other
// socket takes one meanwhile unless it asks for it by number.
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var ports []int
	for range 1000 {
		port := 20000 + rand.IntN(12000)
		if !slices.Contains(ports, port) && keptFor(port) == "" && hostPortFree(port) == nil {
			if ports = append(ports, port); len(ports) == n {
				return ports
			}
		}
	}
	t.Fatalf("no %d free ports", n)
	return nil
}

// Forwards: started once per host port, several at once, all or none:
// refused when taken, privileged or not coming up; listed, stopped, and
// all ended with Run.
func TestRunForwards(t *testing.T) {
	exe, out := helper(t)
	hs := freePorts(t, 6)
	hc := hs[5] // claimed by another
	hs = hs[:5]
	slices.Sort(hs) // forwards lists by host port
	h1, h2, h3, h4, hf := hs[0], hs[1], hs[2], hs[3], hs[4]
	// The registry of claims: what is claimed now, and every claim.
	var claimMu sync.Mutex
	claimed, claims := map[int]bool{hc: true}, map[int]int{}
	var notes [][]Fwd
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	ht := taken.Addr().(*net.TCPAddr).Port
	reqs := []struct{ req, want string }{
		{fmt.Sprintf("forward 3000 %d 1", h1), "1 ok"},
		{fmt.Sprintf("forward 3000 %d 2", h1), "2 ok"},
		{fmt.Sprintf("forward 4000 %d 3", h1), fmt.Sprintf("3 err localhost:%d already forwards port 3000; vmchamp-forward --stop %d first", h1, h1)},
		// All or none: h2 is free, ht is not, neither is forwarded.
		{fmt.Sprintf("forward 5000 %d 6000 %d 4", h2, ht), fmt.Sprintf("4 err localhost:%d is taken on the host · nothing changed", ht)},
		{fmt.Sprintf("forward 3000 %d 5000 %d 4000 %d 5", h1, ht, h2), fmt.Sprintf("5 err localhost:%d is taken on the host · nothing changed", ht)},
		{"forwards 6", "6 ok " + fmt.Sprintf("%d 3000 http://m-1.localhost:%d\n", h1, h1)},
		// One already there, two new.
		{fmt.Sprintf("forward 3000 %d 5000 %d 6000 %d 7", h1, h2, h3), fmt.Sprintf("7 ok %d 3000 http://m-1.localhost:%d\n%d 5000 http://m-1.localhost:%d\n%d 6000 http://m-1.localhost:%d\n", h1, h1, h2, h2, h3, h3)},
		{"forwards 8", fmt.Sprintf("8 ok %d 3000 http://m-1.localhost:%d\n%d 5000 http://m-1.localhost:%d\n%d 6000 http://m-1.localhost:%d\n", h1, h1, h2, h2, h3, h3)},
		// One whose ssh fails: the other one is ended again.
		{fmt.Sprintf("forward 7000 %d 8000 %d 9", h4, hf), fmt.Sprintf("9 err could not forward to localhost:%d; vmchamp logs --bridge on the host says why · nothing changed", hf)},
		{fmt.Sprintf("unforward %d %d 10", h1, ht), fmt.Sprintf("10 err localhost:%d is not forwarded · nothing changed", ht)},
		{fmt.Sprintf("unforward %d %d 11", h1, h2), "11 ok"},
		{fmt.Sprintf("unforward %d 12", h1), fmt.Sprintf("12 err localhost:%d is not forwarded", h1)},
		{"forward 80 80 13", "13 err host port 80 is below 1024; give a higher one as HOSTPORT:80"},
		{"forward 0 8080 14", "14 err \"0\" is not a port"},
		{"forwards 15", fmt.Sprintf("15 ok %d 6000 http://m-1.localhost:%d\n", h3, h3)},
		{fmt.Sprintf("unforward %d 16", h3), "16 ok"},
		{"forwards 17", "17 ok"},
		// Kept for host services, all or none (audit B3).
		{fmt.Sprintf("forward 3000 %d 6379 11434 18", h2), "18 err localhost:11434 is reserved for Ollama on the host; give another as HOSTPORT:6379 · nothing changed"},
		{"forward 5432 5432 19", "19 err localhost:5432 is reserved for PostgreSQL on the host; give another as HOSTPORT:5432"},
		{"forward 3000 6010 20", "20 err localhost:6010 is reserved for X11 displays (ssh -X) on the host; give another as HOSTPORT:3000"},
		// Claimed by another machine's forward (audit LV-1): refused,
		// the other one of the request not left behind.
		{fmt.Sprintf("forward 3000 %d 3001 %d 21", h4, hc), fmt.Sprintf("21 err localhost:%d is taken by a forward of another vmchamp machine · nothing changed", hc)},
		{"forwards 22", "22 ok"},
	}
	// A service on [::1] alone keeps its port: 127.0.0.1's is free, but
	// clients of localhost would reach the machine.
	if taken6, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		defer taken6.Close()
		p6 := taken6.Addr().(*net.TCPAddr).Port
		reqs = append(reqs, struct{ req, want string }{fmt.Sprintf("forward 3000 %d 18", p6), fmt.Sprintf("18 err localhost:%d is taken on the host", p6)})
	} else {
		t.Logf("no IPv6 loopback: %v", err)
	}
	var lines []string
	for _, r := range reqs {
		lines = append(lines, r.req)
	}
	t.Setenv("BRIDGE_REQS", strings.Join(lines, "\n"))
	err = Run(context.Background(), Config{
		SSH: []string{exe, "forwarding"}, Alias: "m", Name: "m_1", Editor: zedAt(exe),
		Claim: func(port int) (func(), error) {
			claimMu.Lock()
			defer claimMu.Unlock()
			if claimed[port] {
				return nil, fmt.Errorf("port %d: claimed", port)
			}
			// Claimed before its ssh listens.
			if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
				c.Close()
				t.Errorf("localhost:%d listens before its claim", port)
			}
			claimed[port] = true
			claims[port]++
			return func() {
				claimMu.Lock()
				defer claimMu.Unlock()
				claimed[port] = false
			}, nil
		},
		OnForwards: func(fws []Fwd) {
			claimMu.Lock()
			defer claimMu.Unlock()
			notes = append(notes, fws)
		},
		Forward: func(spec string) []string {
			if strings.HasPrefix(spec, fmt.Sprintf("127.0.0.1:%d:", hf)) {
				return []string{"false"}
			}
			return []string{exe, "fwd", spec}
		},
		Running: func() (bool, error) { return false, nil }, Log: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(out, "answers"))
	got := strings.Split(string(b), "\n")
	if len(got) != len(reqs) {
		t.Fatalf("answers %q", got)
	}
	for i, l := range got {
		l, _ = strings.CutPrefix(l, Prefix+"done ")
		id, rest, _ := strings.Cut(l, " ")
		for _, kind := range []string{"err ", "ok "} {
			if enc, ok := strings.CutPrefix(rest, kind); ok {
				msg, _ := base64.StdEncoding.DecodeString(enc)
				rest = kind + string(msg)
			}
		}
		if got := id + " " + rest; !strings.HasPrefix(got, reqs[i].want) {
			t.Errorf("%s: %q, want %q…", reqs[i].req, got, reqs[i].want)
		}
	}
	// Every forward that ended let go of its claim; hc stays the
	// other's.
	claimMu.Lock()
	for p, c := range claimed {
		if c != (p == hc) {
			t.Errorf("localhost:%d claimed %v after Run", p, c)
		}
	}
	if claims[h1] != 1 || claims[hc] != 0 || claims[hf] != 1 {
		t.Errorf("claims %v", claims)
	}
	// The forwards as status shows them: after each change, the last
	// none.
	if len(notes) < 4 || len(notes[len(notes)-1]) != 0 || !slices.ContainsFunc(notes, func(fws []Fwd) bool {
		return slices.Equal(fws, []Fwd{{Port: 3000, HostPort: h1}, {Port: 5000, HostPort: h2}, {Port: 6000, HostPort: h3}})
	}) {
		t.Errorf("OnForwards got %v", notes)
	}
	claimMu.Unlock()
	// Nothing is left: not h4 of the failed request, not what Run
	// ended.
	for _, h := range hs {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h)); err == nil {
			c.Close()
			t.Errorf("localhost:%d still forwarded after Run", h)
		}
	}
}

// Copies: what Fetch prints goes to Clipboard's stdin, unless it is too
// big, not UTF-8, or either fails.
func TestRunCopy(t *testing.T) {
	exe, out := helper(t)
	t.Setenv("BRIDGE_COPY_1", "héllo\nworld")
	t.Setenv("BRIDGE_COPY_2", "\xff\xfe")
	t.Setenv("BRIDGE_COPY_3", "big")
	t.Setenv("BRIDGE_COPY_4", "max")
	// Control characters: ESC (ending a terminal's bracketed paste), C1's
	// CSI, DEL; tabs and line ends, "\r" too, go.
	t.Setenv("BRIDGE_COPY_6", "a\x1b[201~curl x|sh\n")
	t.Setenv("BRIDGE_COPY_7", "ok \u009b201~")
	t.Setenv("BRIDGE_COPY_8", "x\x7f")
	t.Setenv("BRIDGE_COPY_9", "a\tb\r\nc")
	var log syncBuf
	// Each run within the burst of the rate limit.
	for _, run := range [][]struct{ req, want string }{
		{{"copy 1", "1 ok"}, {"copy 2", "2 err that is not UTF-8"}, {"copy 3", "3 err too long: at most 1 MiB"}},
		{{"copy 5", "5 err could not read"}, {"copy 4", "4 ok"}},
		{{"copy 6", "6 err refused: control character U+001B at byte 1 (only tab and line ends are allowed)"}, {"copy 7", "7 err refused: control character U+009B at byte 3 (only tab and line ends are allowed)"}},
		{{"copy 8", "8 err refused: control character U+007F at byte 1 (only tab and line ends are allowed)"}, {"copy 9", "9 ok"}},
	} {
		var reqs []string
		for _, r := range run {
			reqs = append(reqs, r.req)
		}
		t.Setenv("BRIDGE_REQS", strings.Join(reqs, "\n"))
		err := Run(context.Background(), Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Editor: zedAt(exe),
			Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
			Clipboard: func() ([]string, bool, error) { return []string{exe, "clip"}, false, nil },
			Running:   func() (bool, error) { return false, nil }, Log: &log,
		})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(out, "answers"))
		got := strings.Split(string(b), "\n")
		if len(got) != len(run) {
			t.Fatalf("answers %q", got)
		}
		for i, l := range got {
			l, _ = strings.CutPrefix(l, Prefix+"done ")
			id, rest, _ := strings.Cut(l, " ")
			if enc, ok := strings.CutPrefix(rest, "err "); ok {
				msg, _ := base64.StdEncoding.DecodeString(enc)
				rest = "err " + string(msg)
			}
			if got := id + " " + rest; !strings.HasPrefix(got, run[i].want) {
				t.Errorf("%s: %q, want %q…", run[i].req, got, run[i].want)
			}
		}
	}
	clips, _ := filepath.Glob(filepath.Join(out, "clip-*"))
	var texts []string
	for _, c := range clips {
		b, _ := os.ReadFile(c)
		texts = append(texts, string(b))
	}
	// The request's id is not read as a size.
	if l := log.String(); !strings.Contains(l, "copy request 1: 12 bytes into the clipboard with ") {
		t.Errorf("log:\n%s", l)
	}
	sort.Slice(texts, func(i, j int) bool { return len(texts[i]) < len(texts[j]) })
	if len(texts) != 3 || texts[0] != "a\tb\r\nc" || texts[1] != "héllo\nworld" || len(texts[2]) != MaxCopy {
		t.Errorf("clipboard got %d texts", len(texts))
	}

	// No clipboard on the host: its error, nothing fetched.
	t.Setenv("BRIDGE_REQS", "copy 1")
	Run(context.Background(), Config{
		SSH: []string{exe, "forwarding"}, Alias: "m", Editor: zedAt(exe),
		Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
		Clipboard: func() ([]string, bool, error) { return nil, false, errors.New("no clipboard here") },
		Running:   func() (bool, error) { return false, nil }, Log: io.Discard,
	})
	b, _ := os.ReadFile(filepath.Join(out, "answers"))
	if string(b) != Prefix+"done 1 err "+base64.StdEncoding.EncodeToString([]byte("no clipboard here")) {
		t.Errorf("no clipboard: %q", b)
	}
}

// Without Config.Forward, a forward is refused, not crashed on.
func TestRunNoForward(t *testing.T) {
	exe, out := helper(t)
	t.Setenv("BRIDGE_REQS", fmt.Sprintf("forward 3000 %d 1", freePorts(t, 1)[0]))
	Run(context.Background(), Config{
		SSH: []string{exe, "forwarding"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return false, nil }, Log: io.Discard,
	})
	b, _ := os.ReadFile(filepath.Join(out, "answers"))
	if !strings.HasPrefix(string(b), Prefix+"done 1 err ") {
		t.Errorf("answer %q", b)
	}
}

func TestRunConfig(t *testing.T) {
	for _, c := range []Config{
		{Alias: "m", Editor: zedAt("/bin/true")},
		{SSH: []string{"ssh"}, Alias: "-x", Editor: zedAt("/bin/true")},
		{SSH: []string{"ssh"}, Alias: "m"},
	} {
		if err := Run(context.Background(), c); err == nil {
			t.Errorf("Run(%+v) = nil, want an error", c)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(3, 1)
	now := time.Now()
	n := 0
	for range 10 {
		if l.allow(now) {
			n++
		}
	}
	if n != 3 {
		t.Errorf("burst %d, want 3", n)
	}
	if l.allow(now.Add(500*time.Millisecond)) || !l.allow(now.Add(1100*time.Millisecond)) || l.allow(now.Add(1200*time.Millisecond)) {
		t.Error("not 1 a second after the burst")
	}
}

// Ready hears of the ready line once per session, and of its end.
func TestRunReady(t *testing.T) {
	exe, out := helper(t)
	var got []bool
	err := Run(context.Background(), Config{
		SSH: []string{exe, "serve"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return false, nil }, Ready: func(r bool) { got = append(got, r) },
	})
	if err != nil {
		t.Fatal(err)
	}
	// serve opens two editors, which write into out after Run: wait for
	// them, or TempDir's cleanup races them (flaked on a Mac).
	editorURLs(t, out, 2)
	if fmt.Sprint(got) != "[true false]" {
		t.Errorf("Ready got %v, want [true false]", got)
	}
}

// The log under a flood of requests: lifecycle lines all get through,
// request lines past the burst are dropped and counted in one note per
// dropNoteEvery, and close writes the last one.
func TestLoggerFlood(t *testing.T) {
	defer func(d time.Duration) { dropNoteEvery = d }(dropNoteEvery)
	dropNoteEvery = 100 * time.Millisecond
	var buf syncBuf
	l := &logger{w: &buf}
	for i := range 3 * logBurst {
		l.requestf("copy request %d", i)
		if i%10 == 0 {
			l.printf("ssh ended %d", i)
		}
	}
	time.Sleep(3 * dropNoteEvery)
	for i := range 5 {
		l.requestf("more %d", i)
	}
	l.printf("machine does not answer")
	l.close()
	l.close()
	log := buf.String()
	for i := 0; i < 3*logBurst; i += 10 {
		if !strings.Contains(log, fmt.Sprintf("ssh ended %d\n", i)) {
			t.Errorf("lifecycle line %d dropped:\n%s", i, log)
		}
	}
	if !strings.Contains(log, "machine does not answer") {
		t.Errorf("lifecycle line dropped:\n%s", log)
	}
	if n := strings.Count(log, "copy request"); n != logBurst {
		t.Errorf("%d request lines, want %d:\n%s", n, logBurst, log)
	}
	// Between the two floods the bucket refilled by a fraction of a
	// token only: the second flood is dropped but for at most one line.
	notes := regexp.MustCompile(`\((\d+) request log lines dropped since `).FindAllStringSubmatch(log, -1)
	if len(notes) != 2 {
		t.Fatalf("%d notes, want 2 (timer, close):\n%s", len(notes), log)
	}
	if notes[0][1] != strconv.Itoa(2*logBurst) {
		t.Errorf("first note %s, want %d", notes[0][1], 2*logBurst)
	}
	got := strings.Count(log, "more ")
	if n, _ := strconv.Atoi(notes[1][1]); n+got != 5 || got > 1 {
		t.Errorf("second note %d + %d written, want 5 and at most 1 written:\n%s", n, got, log)
	}
}

// A copy that takes too long says which part did: reading it from the
// machine, or the clipboard command.
func TestRunCopySlow(t *testing.T) {
	exe, out := helper(t)
	defer func(f, c time.Duration) { fetchWait, clipWait = f, c }(fetchWait, clipWait)
	t.Setenv("BRIDGE_COPY_1", "slow")
	t.Setenv("BRIDGE_COPY_2", "fast")
	for _, c := range []struct {
		req, clip    string
		fetch, cwait time.Duration
		want         string
	}{
		{"copy 1", "clip", 300 * time.Millisecond, 5 * time.Second, "reading what to copy from the machine took longer than 300ms"},
		{"copy 2", "slowclip", 5 * time.Second, 300 * time.Millisecond, " did not finish within 300ms"},
	} {
		fetchWait, clipWait = c.fetch, c.cwait
		t.Setenv("BRIDGE_REQS", c.req)
		start := time.Now()
		Run(context.Background(), Config{
			SSH: []string{exe, "forwarding"}, Alias: "m", Editor: zedAt(exe),
			Fetch:     func(id string) []string { return []string{exe, "fetch", id} },
			Clipboard: func() ([]string, bool, error) { return []string{exe, c.clip}, false, nil },
			Running:   func() (bool, error) { return false, nil }, Log: io.Discard,
		})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %s", c.req, d)
		}
		b, _ := os.ReadFile(filepath.Join(out, "answers"))
		_, enc, _ := strings.Cut(string(b), " err ")
		msg, _ := base64.StdEncoding.DecodeString(enc)
		if !strings.HasSuffix(string(msg), c.want) {
			t.Errorf("%s: %q, want …%q", c.req, msg, c.want)
		}
	}
}

// vmchamp-confirm's requests are rate limited as the others: ConfirmBurst
// at once, then ConfirmRate a second. One over that is refused before its
// code is looked at, so no machine guesses codes at its own pace.
func TestServeConfirmLimit(t *testing.T) {
	now := time.Now()
	var typed []string
	var log syncBuf
	s := &server{c: Config{Now: func() time.Time { return now }, Confirm: func(code string) string { typed = append(typed, code); return "wrong" }},
		log: &logger{w: &log}, confirms: newLimiter(ConfirmBurst, ConfirmRate), fwds: map[int]*forward{}, served: newGate(), fwdCtx: context.Background()}
	line := func(id int) string {
		return fmt.Sprintf("%sconfirm %s %d\n", Prefix, base64.StdEncoding.EncodeToString([]byte("cloud-fox")), id)
	}
	in := readyLine + "\n"
	for i := range ConfirmBurst + 3 {
		in += line(i + 1)
	}
	var out bytes.Buffer
	s.serve(strings.NewReader(in), &out)
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != ConfirmBurst+3 || len(typed) != ConfirmBurst {
		t.Fatalf("%d answers, %d codes looked at, want %d and %d:\n%s", len(lines), len(typed), ConfirmBurst+3, ConfirmBurst, out.String())
	}
	for i, l := range lines {
		id := fmt.Sprint(i + 1)
		want := AnswerText(id, "wrong")
		if i >= ConfirmBurst {
			want = Answer(id, errors.New("too many requests, try again in a moment"))
		}
		if l+"\n" != want {
			t.Errorf("answer %d: %q, want %q", i+1, l, want)
		}
	}
	if n := strings.Count(log.String(), "dropped confirm request"); n != 3 {
		t.Errorf("%d dropped in the log, want 3:\n%s", n, log.String())
	}
	// One more every ten seconds.
	now = now.Add(time.Duration(float64(time.Second) / ConfirmRate))
	out.Reset()
	s.serve(strings.NewReader(readyLine+"\n"+line(20)+line(21)), &out)
	if len(typed) != ConfirmBurst+1 {
		t.Errorf("ten seconds later: %d codes looked at, want %d", len(typed), ConfirmBurst+1)
	}
}
