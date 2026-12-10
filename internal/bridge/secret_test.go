package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/secret"
)

func TestParseSecret(t *testing.T) {
	for _, c := range []struct {
		line          string
		name, claim   string
		id            string
		bad, answered bool
	}{
		{line: Prefix + "secret gh-token - 42", name: "gh-token", id: "42"},
		{line: Prefix + "secret a.b_c " + b64("gh release create v1") + " 7", name: "a.b_c", claim: "gh release create v1", id: "7"},
		{line: Prefix + "secrets 9", id: "9"},
		{line: Prefix + "secret Gh - 3", bad: true, answered: true},
		{line: Prefix + "secret ../x - 3", bad: true, answered: true},
		{line: Prefix + "secret gh " + b64(strings.Repeat("x", MaxClaimIn+1)) + " 3", bad: true, answered: true},
		{line: Prefix + "secret gh -- 3", bad: true, answered: true},
		{line: Prefix + "secret gh - x", bad: true},
		{line: Prefix + "secret gh 3", bad: true},
		{line: Prefix + "secret gh - 3 4", bad: true},
		{line: Prefix + "secrets", bad: true},
		{line: Prefix + "secrets 1 2", bad: true},
	} {
		req, err := Parse(c.line)
		switch {
		case c.bad && err == nil:
			t.Errorf("%q accepted: %+v", c.line, req)
		case c.bad && c.answered != (req.ID != ""):
			t.Errorf("%q: id %q", c.line, req.ID)
		case !c.bad && (err != nil || req.Secret != c.name || req.Claim != c.claim || req.ID != c.id):
			t.Errorf("%q: %+v %v", c.line, req, err)
		}
	}
}

// FuzzParseSecret: an accepted secret request has a valid name, a claim
// within MaxClaimIn and a valid id; nothing panics.
func FuzzParseSecret(f *testing.F) {
	for _, s := range []string{Prefix + "secret gh-token - 42", Prefix + "secret a " + b64("x y") + " 1", Prefix + "secrets 3", Prefix + "secret  - 1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		req, err := Parse(line)
		if err != nil || (req.Op != "secret" && req.Op != "secrets") {
			return
		}
		if !validID(req.ID) || len(req.Claim) > MaxClaimIn || req.Op == "secret" && !secret.ValidName(req.Secret) {
			t.Fatalf("%q: %+v", line, req)
		}
	})
}

// fakeClock is a clock the test moves.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// secretRig is a server with a list of one file, gh, a desktop the test
// answers and a put that writes into a dir.
type secretRig struct {
	t       *testing.T
	s       *server
	out     *syncBuf // the answers
	log     *syncBuf
	clock   *fakeClock
	put     string // dir: put.<id> holds what went into the machine
	asks    chan chan SecretAnswer
	desktop bool     // Ask shows a question
	noticed []string // Notice bodies
	way     string   // what Notice says
	mu      sync.Mutex
	es      []secret.Entry
}

func newSecretRig(t *testing.T) *secretRig {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	os.MkdirAll(home, 0o700)
	os.WriteFile(filepath.Join(home, "tok"), []byte("s3cr3t-c0ntent\n"), 0o600)
	r := &secretRig{t: t, out: &syncBuf{}, log: &syncBuf{}, clock: &fakeClock{t: time.Date(2026, 12, 9, 15, 30, 0, 0, time.Local)},
		put: dir, asks: make(chan chan SecretAnswer, 8), desktop: true, way: NoticeDBus,
		es: []secret.Entry{{Name: "gh", Path: "~/tok", Comment: "GitHub token"}, {Name: "npm", Path: "~/tok"}, {Name: "x1", Path: "~/tok"}, {Name: "x2", Path: "~/tok"}}}
	rules := secret.Rules{Home: home, UID: os.Getuid()}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &server{
		c: Config{Name: "app", Now: r.clock.now,
			Notice: func(title, body string) (string, string) {
				r.mu.Lock()
				defer r.mu.Unlock()
				r.noticed = append(r.noticed, body)
				return r.way, "test"
			},
			Secret: &SecretConfig{
				List:  func() ([]secret.Entry, error) { r.mu.Lock(); defer r.mu.Unlock(); return r.es, nil },
				Check: rules.Check, Read: rules.Read,
				Put: func(id string) []string { return []string{"sh", "-c", "cat > " + filepath.Join(dir, "put."+id)} },
				Ask: func(ctx context.Context, q Question) (<-chan SecretAnswer, string) {
					if !r.desktop {
						return nil, "no buttons"
					}
					ch := make(chan SecretAnswer, 1)
					r.asks <- ch
					go func() { <-ctx.Done(); close(ch) }()
					return ch, ""
				},
				Network: func() string { return "filtered" },
				Project: "~/src/app",
			}},
		log: &logger{w: r.log}, nets: newLimiter(netBurst, netRate), sec: newSecrets(), fwdCtx: ctx,
	}
	s.setOut(newAnswers(r.out, s.log))
	r.s = s
	return r
}

// ask sends a secret request for name with id.
func (r *secretRig) ask(name, id string) {
	r.s.secretReq(Request{Op: "secret", Secret: name, ID: id, Claim: "gh release create v1"})
}

// wait waits for an answer line to id that starts with want, and is
// its rest.
func (r *secretRig) wait(id, want string) string {
	r.t.Helper()
	pre := Prefix + "done " + id + " " + want
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range strings.Split(r.out.String(), "\n") {
			if rest, ok := strings.CutPrefix(l, pre); ok {
				return rest
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("no %q for %s in:\n%s\nlog:\n%s", want, id, r.out.String(), r.log.String())
	return ""
}

// desk is the next desktop question's answer channel.
func (r *secretRig) desk() chan SecretAnswer {
	r.t.Helper()
	select {
	case ch := <-r.asks:
		return ch
	case <-time.After(10 * time.Second):
		r.t.Fatal("no desktop question")
	}
	return nil
}

func (r *secretRig) put1(id string) string {
	b, _ := os.ReadFile(filepath.Join(r.put, "put."+id))
	return string(b)
}

func noText(enc string) string {
	b, _ := base64.StdEncoding.DecodeString(enc)
	return string(b)
}

// Once, 10 min with its reuse and its end, a no with its cooldown; the
// content goes only into the machine, never into the log.
func TestSecretFlow(t *testing.T) {
	r := newSecretRig(t)
	r.ask("gh", "1")
	r.desk() <- SecretAnswer{Choice: ChoiceOnce, By: WayDesktop}
	if w := r.wait("1", "asking "); w != "desktop,pending" {
		t.Errorf("ways %q", w)
	}
	r.wait("1", "ok file")
	if got := r.put1("1"); got != "s3cr3t-c0ntent\n" {
		t.Errorf("put %q", got)
	}
	// Once: the next asks again; 10 min this time.
	r.ask("gh", "2")
	r.desk() <- SecretAnswer{Choice: Choice10m, By: WayDesktop}
	r.wait("2", "ok file")
	st := r.s.secretState()
	if len(st.Grants) != 1 || st.Grants[0].Until != r.clock.now().Add(SecretGrant) {
		t.Errorf("grants %+v", st.Grants)
	}
	// Under the grant: no question, a notice.
	r.ask("gh", "3")
	r.wait("3", "ok file")
	if strings.Contains(r.out.String(), "done 3 asking") {
		t.Error("asked under a grant")
	}
	r.mu.Lock()
	if len(r.noticed) != 1 || r.noticed[0] != "read gh (until 15:40)" {
		t.Errorf("notices %q", r.noticed)
	}
	r.mu.Unlock()
	// The grant ends after 10 min.
	r.clock.add(SecretGrant + time.Second)
	r.ask("gh", "4")
	r.desk() <- SecretAnswer{Choice: ChoiceDeny, By: WayDesktop}
	if w := noText(r.wait("4", "no denied ")); w != "the user said no" {
		t.Errorf("deny text %q", w)
	}
	// Too soon after a no: refused without asking, until the cooldown ends.
	r.clock.add(SecretCooldown - time.Second)
	r.ask("gh", "5")
	if w := noText(r.wait("5", "no denied ")); !strings.Contains(w, "too soon") {
		t.Errorf("cooldown %q", w)
	}
	r.clock.add(2 * time.Second)
	r.s.sec.lim = newLimiter(SecretBurst, SecretRate) // the rate is not under test here
	r.ask("gh", "6")
	r.desk() <- SecretAnswer{Choice: ChoiceStop, By: WayDesktop}
	r.wait("6", "ok file")
	r.clock.add(24 * time.Hour)
	r.ask("gh", "7")
	r.wait("7", "ok file")
	// A changed path ends the grant; forget ends it too.
	r.mu.Lock()
	r.es[0].Comment = "changed"
	r.mu.Unlock()
	r.s.sec.lim = newLimiter(SecretBurst, SecretRate)
	r.ask("gh", "8")
	r.desk() <- SecretAnswer{Choice: ChoiceDeny, By: WayDesktop}
	r.wait("8", "no denied")
	if log := r.log.String(); strings.Contains(log, "s3cr3t") || strings.Contains(log, base64.StdEncoding.EncodeToString([]byte("s3cr3t-c0ntent\n"))) {
		t.Errorf("the content in the log:\n%s", log)
	}
	for _, want := range []string{"secret request 1: gh (the machine says: \"gh release create v1\"): asking (desktop, pending)", "gh (the machine says: \"gh release create v1\"): allowed once by the user (desktop): 15 bytes given",
		"under the grant until 15:40: 15 bytes given", "gh denied by the user (desktop)", "allowed until the machine stops"} {
		if !strings.Contains(r.log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, r.log.String())
		}
	}
}

// Unknown names, busy names, too many open, the rate limit, a refused
// path; nobody to ask; the pending command's answer, first one wins.
func TestSecretRefusals(t *testing.T) {
	r := newSecretRig(t)
	r.ask("nope", "1")
	r.wait("1", "no unknown ")
	r.ask("gh", "2")
	d2 := r.desk()
	r.ask("gh", "3")
	if w := noText(r.wait("3", "no busy ")); !strings.Contains(w, "another request for gh is open") {
		t.Errorf("busy %q", w)
	}
	r.clock.add(time.Minute)
	r.ask("npm", "4")
	r.desk()
	r.clock.add(time.Second)
	r.ask("x1", "5")
	r.desk()
	r.clock.add(time.Minute)
	r.ask("x2", "6")
	if w := noText(r.wait("6", "no busy ")); !strings.Contains(w, "3 questions are open") {
		t.Errorf("full %q", w)
	}
	st := r.s.secretState()
	if len(st.Pending) != 3 || st.Pending[0].Name != "x1" || st.Pending[2].Name != "gh" || st.Pending[2].Network != "filtered" {
		t.Errorf("pending, newest first: %+v", st.Pending)
	}
	// The pending command answers; the desktop's later answer is too late.
	if err := r.s.secretAnswer("2", "gh", ChoiceOnce); err != nil {
		t.Fatal(err)
	}
	r.wait("2", "ok file")
	_ = d2 // taken back: the desktop's answer would come too late
	if err := r.s.secretAnswer("2", "gh", ChoiceDeny); !errors.Is(err, ErrAnswered) {
		t.Errorf("answered twice: %v", err)
	}
	if err := r.s.secretAnswer("4", "npm", "yes"); err == nil {
		t.Error("a bad choice taken")
	}
	// The rate: burst 3, one every 10 s; refusals count.
	r2 := newSecretRig(t)
	for i, id := range []string{"1", "2", "3"} {
		r2.ask("nope", id)
		r2.wait(id, "no unknown")
		_ = i
	}
	r2.ask("nope", "4")
	r2.wait("4", "no limit ")
	r2.clock.add(10 * time.Second)
	r2.ask("nope", "5")
	r2.wait("5", "no unknown")

	// Refused by the path rules: before asking.
	r3 := newSecretRig(t)
	r3.mu.Lock()
	r3.es[0].Path = "/proc/self/environ"
	r3.mu.Unlock()
	r3.ask("gh", "1")
	if w := noText(r3.wait("1", "no refused ")); !strings.Contains(w, "which a machine can write") || strings.Contains(w, "/proc") {
		t.Errorf("refused %q", w)
	}
	// No desktop, nobody to tell: nobody, at once.
	r3.desktop, r3.way = false, NoticeNone
	r3.ask("npm", "2")
	r3.wait("2", "no nobody ")
	// No desktop buttons, but a notice: pending alone.
	r3.way = NoticeDBus
	r3.ask("x1", "3")
	if w := r3.wait("3", "asking "); w != "notice,pending" {
		t.Errorf("ways %q", w)
	}
	r3.mu.Lock()
	if n := r3.noticed[len(r3.noticed)-1]; n != "asks for x1: answer on the host with vmchamp secret pending" {
		t.Errorf("notice %q", n)
	}
	r3.mu.Unlock()
	if err := r3.s.secretAnswer("3", "x1", ChoiceDeny); err != nil {
		t.Fatal(err)
	}
	r3.wait("3", "no denied")
}

// Nobody answers in time: a no, and the desktop question is taken back.
func TestSecretTimeout(t *testing.T) {
	defer func(d time.Duration) { secretWait = d }(secretWait)
	secretWait = 200 * time.Millisecond
	r := newSecretRig(t)
	r.ask("gh", "1")
	ch := r.desk()
	r.wait("1", "no timeout ")
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("an answer on a question taken back")
		}
	case <-time.After(5 * time.Second):
		t.Error("the desktop question was not taken back")
	}
	if len(r.s.secretState().Pending) != 0 {
		t.Error("still pending")
	}
}

// The secrets list: names and comments, never paths.
func TestSecretsList(t *testing.T) {
	r := newSecretRig(t)
	text, err := r.s.secretsList(Request{Op: "secrets", ID: "1"})
	if err != nil || text != "gh\tGitHub token\nnpm\t\nx1\t\nx2\t\n" {
		t.Errorf("%q %v", text, err)
	}
}

// The host socket: state, answer, forget; only the user.
func TestSecretSocket(t *testing.T) {
	r := newSecretRig(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	// A long path takes the /proc/self/fd way.
	path := filepath.Join(dir, strings.Repeat("d", 60), strings.Repeat("s", 50)+".bridge.sock")
	os.MkdirAll(filepath.Dir(path), 0o700)
	stop, err := r.s.serveSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v %v", fi.Mode(), err)
	}
	r.ask("gh", "7")
	r.desk()
	r.wait("7", "asking")
	a, err := SockCall(path, SockRequest{Op: "state"})
	if err != nil || a.State == nil || len(a.State.Pending) != 1 || a.State.Pending[0].Path == "" || a.State.Machine != "app" {
		t.Fatalf("%+v %v", a, err)
	}
	if a, err := SockCall(path, SockRequest{Op: "answer", ID: "7", Name: "gh", Choice: Choice10m}); err != nil || a.Error != "" {
		t.Fatalf("%+v %v", a, err)
	}
	r.wait("7", "ok file")
	if a, _ := SockCall(path, SockRequest{Op: "answer", ID: "7", Name: "gh", Choice: ChoiceOnce}); a.Error == "" {
		t.Error("answered twice")
	}
	if a, _ := SockCall(path, SockRequest{Op: "state"}); len(a.State.Grants) != 1 {
		t.Errorf("grants %+v", a.State)
	}
	SockCall(path, SockRequest{Op: "forget", Name: "gh"})
	if a, _ := SockCall(path, SockRequest{Op: "state"}); len(a.State.Grants) != 0 {
		t.Errorf("forget left %+v", a.State.Grants)
	}
	if a, _ := SockCall(path, SockRequest{Op: "x"}); a.Error == "" {
		t.Error("unknown op")
	}
	stop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("socket left: %v", err)
	}
}

func TestAskText(t *testing.T) {
	title, body := AskText(Question{Machine: "app", Project: "~/src/app", Network: "filtered", Name: "gh-token", Comment: "GitHub token for releases", Path: "/home/u/.config/gh/token", Claim: "gh release create v1"})
	if title != "vmchamp · app asks for gh-token" || body != "Machine app (project ~/src/app), network filtered\ngh-token: GitHub token for releases\nFile: /home/u/.config/gh/token\nAsked by (the machine says): gh release create v1" {
		t.Errorf("%q\n%s", title, body)
	}
}

// Under a grant, a second request for a name being read is busy: the
// command runs once at a time, a keyring asks to unlock once.
func TestSecretOneReadAtATime(t *testing.T) {
	r := newSecretRig(t)
	home := filepath.Join(r.put, "home")
	os.WriteFile(filepath.Join(home, "slow"), []byte("#!/bin/sh\nsleep 1\nprintf v\n"), 0o700)
	r.mu.Lock()
	r.es = append(r.es, secret.Entry{Name: "slow", Cmd: []string{"~/slow"}})
	r.mu.Unlock()
	r.ask("slow", "1")
	r.desk() <- SecretAnswer{Choice: Choice10m, By: WayDesktop}
	r.wait("1", "reading")
	r.ask("slow", "2")
	if w := noText(r.wait("2", "no busy ")); !strings.Contains(w, "being read") {
		t.Errorf("%q", w)
	}
	r.wait("1", "ok file")
	// Done: the grant reads again.
	r.ask("slow", "3")
	r.wait("3", "ok file")
}

func TestAskTextFrom(t *testing.T) {
	_, body := AskText(Question{Machine: "app", Name: "npm", From: "keyring Title=npm"})
	if body != "Machine app\nnpm\nFrom: keyring Title=npm" {
		t.Errorf("%s", body)
	}
}

// A command as the source: the machine hears "reading" before the read
// (an unlock may take a while), gets the value on a yes, and of a
// failure only secret.MachineText: the command's stderr (which here even
// holds the value) stays in the log, cut.
func TestSecretCommand(t *testing.T) {
	r := newSecretRig(t)
	home := filepath.Join(r.put, "home")
	os.WriteFile(filepath.Join(home, "ok"), []byte("#!/bin/sh\nprintf 'v4lue-%s' \"$VMCHAMP_SECRET\"\n"), 0o700)
	os.WriteFile(filepath.Join(home, "bad"), []byte("#!/bin/sh\necho 'vault: token leaked-v4lue denied for vault.corp' >&2\nprintf leaked-v4lue\nexit 2\n"), 0o700)
	r.mu.Lock()
	r.es = append(r.es, secret.Entry{Name: "c-ok", Cmd: []string{"~/ok"}}, secret.Entry{Name: "c-bad", Cmd: []string{"~/bad"}})
	r.mu.Unlock()

	r.ask("c-ok", "1")
	r.desk() <- SecretAnswer{Choice: ChoiceOnce, By: WayDesktop}
	r.wait("1", "reading")
	r.wait("1", "ok file")
	if got := r.put1("1"); got != "v4lue-c-ok" {
		t.Errorf("put %q", got)
	}
	if !strings.Contains(r.log.String(), "from your command "+filepath.Join(home, "ok")) {
		t.Errorf("log:\n%s", r.log.String())
	}

	r.ask("c-bad", "2")
	r.desk() <- SecretAnswer{Choice: ChoiceOnce, By: WayDesktop}
	r.wait("2", "reading")
	if w := noText(r.wait("2", "no refused ")); w != secret.MachineText {
		t.Errorf("the machine learns %q", w)
	}
	log := r.log.String()
	if strings.Contains(log, "leaked-v4lue") || strings.Contains(r.out.String(), "vault.corp") || !strings.Contains(log, "vault: token [cut] denied for vault.corp") {
		t.Errorf("log:\n%s\nout:\n%s", log, r.out.String())
	}
	// A file never says "reading".
	r.ask("npm", "3")
	r.desk() <- SecretAnswer{Choice: ChoiceOnce, By: WayDesktop}
	r.wait("3", "ok file")
	if strings.Contains(r.out.String(), "done 3 reading") {
		t.Error("reading for a file")
	}
}
