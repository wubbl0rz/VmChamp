package sshagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// shortDir is a temp dir with a short path: unix sockets take 108 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// testAgent starts a real ssh-agent for the test (killed at its end).
func testAgent(t *testing.T) Upstream {
	t.Helper()
	if _, err := exec.LookPath("ssh-agent"); err != nil {
		t.Skip("no ssh-agent")
	}
	u := Upstream{Dir: filepath.Join(shortDir(t), "a")}
	if err := u.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if pid := u.Pid(); pid != "" {
			exec.Command("kill", pid).Run()
		}
	})
	return u
}

// newKey makes an ed25519 key: its file (no passphrase) and .pub in dir.
func newKey(t *testing.T, dir, name string) (path string, signer ssh.Signer, priv ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, name)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err = ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, signer, priv
}

func TestRecords(t *testing.T) {
	r := Records{Dir: filepath.Join(t.TempDir(), "keys")}
	if all, err := r.All(); err != nil || len(all) != 0 {
		t.Fatalf("empty: %v %v", all, err)
	}
	rec := Record{Name: "github", Path: "/home/me/.ssh/github", Fingerprint: "SHA256:abc"}
	if err := r.Put(rec); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Get("github"); err != nil || got != rec {
		t.Errorf("get: %v %v", got, err)
	}
	if fi, _ := os.Stat(r.file("github")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if _, err := r.Get("other"); !errors.Is(err, ErrNoRecord) {
		t.Errorf("missing: %v", err)
	}
	for _, bad := range []string{"../x", "", "A", "-x"} {
		if err := r.Put(Record{Name: bad, Path: "/x", Fingerprint: "SHA256:x"}); err == nil {
			t.Errorf("name %q taken", bad)
		}
	}
	// A record with a relative path does not read.
	os.WriteFile(r.file("bad"), []byte("path = \"x\"\nfingerprint = \"SHA256:x\"\n"), 0o600)
	if _, err := r.Get("bad"); err == nil {
		t.Error("relative path read")
	}
	if all, _ := r.All(); len(all) != 1 || all[0].Name != "github" {
		t.Errorf("all: %v", all)
	}
	if err := r.Drop("github"); err != nil {
		t.Fatal(err)
	}
	if err := r.Drop("github"); err != nil {
		t.Errorf("drop twice: %v", err)
	}
}

func TestPublicKeyNeedsPub(t *testing.T) {
	dir := t.TempDir()
	path, signer, _ := newKey(t, dir, "k")
	pk, err := PublicKey(path)
	if err != nil || Fingerprint(pk) != Fingerprint(signer.PublicKey()) || KeyType(pk) != "ed25519" {
		t.Fatalf("%v %v", pk, err)
	}
	os.Remove(path + ".pub")
	if _, err := PublicKey(path); err == nil || !strings.Contains(err.Error(), "ssh-keygen -y -f") {
		t.Errorf("without .pub: %v", err)
	}
}

func sshStr(b []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
	return append(out, b...)
}

func TestWhat(t *testing.T) {
	sig := slices.Concat([]byte("SSHSIG"), sshStr([]byte("git")), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
	if u := What(sig, nil, ""); u.Kind != UseSig || u.Namespace != "git" || u.String() != "sign a git commit or tag" {
		t.Errorf("sig: %+v %q", u, u)
	}
	file := slices.Concat([]byte("SSHSIG"), sshStr([]byte("file")), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
	if u := What(file, nil, ""); u.String() != "sign file data" || u.With("k") != "sign file data with k" {
		t.Errorf("file: %q", u)
	}
	sid := []byte("session-id-0123456789")
	login := slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte("git")), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey")), []byte{1}, sshStr([]byte("ssh-ed25519")), sshStr([]byte("k")))
	if u := What(login, nil, ""); u.Kind != UseLogin || u.User != "git" || u.String() != "log in as git at an unknown host" {
		t.Errorf("login: %+v %q", u, u)
	}
	if u := What(login, sid, "github.com"); u.String() != "log in as git@github.com" {
		t.Errorf("bound login: %q", u)
	}
	// Another session's binding names no host.
	if u := What(login, []byte("other"), "github.com"); u.Host != "" {
		t.Errorf("other session: %+v", u)
	}
	// A user name with control chars and spaces is made printable.
	evil := slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte("a\x1b[31m b")), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey")), []byte{1})
	if u := What(evil, nil, ""); u.User != "a?[31m?b" {
		t.Errorf("evil user: %q", u.User)
	}
	for _, junk := range [][]byte{nil, []byte("SSHSIG"), {0, 0, 0, 9}, []byte("SSHSIG\x00\x00\x00\x03git")} {
		if u := What(junk, nil, ""); u.Kind != UseOther || u.String() != "sign data" || u.With("k") != "sign with k" {
			t.Errorf("%q: %+v", junk, u)
		}
	}
}

// hostboundLogin is the sign data of a login of user in the session sid
// as OpenSSH 8.9 and later sign it for a server that offers it: the
// method publickey-hostbound-v00@openssh.com, and the server's host key
// after the user's key.
func hostboundLogin(sid []byte, user string, key, hostKey ssh.PublicKey) []byte {
	return slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte(user)), sshStr([]byte("ssh-connection")),
		sshStr([]byte("publickey-hostbound-v00@openssh.com")), []byte{1}, sshStr([]byte(key.Type())), sshStr(key.Marshal()), sshStr(hostKey.Marshal()))
}

// A hostbound login reads as a plain publickey one: its user, and the
// host of the checked binding if it is for that session and names the
// host key of the binding. One that names another host key than the
// binding is no login for the question, and gets no host.
func TestWhatHostbound(t *testing.T) {
	dir := t.TempDir()
	_, mine, _ := newKey(t, dir, "mine")
	_, host, _ := newKey(t, dir, "host")
	_, other, _ := newKey(t, dir, "other")
	sid := []byte("0123456789abcdef0123456789abcdef")
	plain := slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte("git")), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey")), []byte{1}, sshStr([]byte("ssh-ed25519")), sshStr(mine.PublicKey().Marshal()))
	bound := hostboundLogin(sid, "git", mine.PublicKey(), host.PublicKey())
	hk := host.PublicKey().Marshal()
	// No binding: a login, the host unknown.
	if u := what(bound, nil, nil, ""); u != what(plain, nil, nil, "") || u.With("github") != "log in as git at an unknown host with github" {
		t.Errorf("without a binding: %+v, %q", u, u.With("github"))
	}
	// The binding of this session and this host key: as the plain one.
	if u := what(bound, sid, hk, "github.com"); u != what(plain, sid, hk, "github.com") || u.With("github") != "log in as git@github.com with github" {
		t.Errorf("bound: %+v, %q", u, u.With("github"))
	}
	// The binding of another session, the same host key: no host.
	if u := what(bound, []byte("another session"), hk, "github.com"); u.Kind != UseLogin || u.User != "git" || u.Host != "" {
		t.Errorf("another session: %+v", u)
	}
	// It names another host key than the binding (or the binding's is
	// not known, as for What): neither a login nor a host.
	for name, u := range map[string]Use{
		"another host key":   what(hostboundLogin(sid, "git", mine.PublicKey(), other.PublicKey()), sid, hk, "github.com"),
		"no bound key":       What(bound, sid, "github.com"),
		"a host key of junk": what(slices.Concat(bound[:len(bound)-len(sshStr(hk))], sshStr([]byte("junk"))), sid, hk, "github.com"),
	} {
		if u != (Use{Kind: UseOther}) || u.With("github") != "sign with github" {
			t.Errorf("%s: %+v, %q", name, u, u.With("github"))
		}
	}
	// Not the layout: more after the host key, no host key, an empty one.
	for name, d := range map[string][]byte{
		"more after the host key": append(slices.Clone(bound), 0),
		"no host key":             bound[:len(bound)-len(sshStr(hk))],
		"an empty host key":       slices.Concat(bound[:len(bound)-len(sshStr(hk))], sshStr(nil)),
		"another method":          slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte("git")), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey-hostbound-v01@openssh.com")), []byte{1}, sshStr([]byte("ssh-ed25519")), sshStr(mine.PublicKey().Marshal()), sshStr(hk)),
	} {
		if u := what(d, nil, nil, ""); u != (Use{Kind: UseOther}) {
			t.Errorf("%s: %+v", name, u)
		}
	}
}

// Names from the machine in the title of a question: letters that show
// as blanks are dropped (the list the notices of the bridge use), and a
// name is cut to maxField runes. So a user name cannot pass for a name,
// more words and a key, nor push the end of the title, which the proxy
// writes, out of a notification.
func TestWhatBlankAndLong(t *testing.T) {
	blanks := func(r rune, n int) string { return strings.Repeat(string(r), n) }
	sid := []byte("session-id-0123456789")
	login := func(user string) []byte {
		return slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte(user)), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey")), []byte{1}, sshStr([]byte("ssh-ed25519")), sshStr([]byte("k")))
	}
	// The braille blank, the Hangul fillers and the combining grapheme
	// joiner: none is a space or a format character for Unicode.
	evil := "git@github.com" + blanks(0x2800, 1) + "with" + blanks(0x3164, 1) + "deploy" + blanks(0x2800, 20) + blanks(0x3164, 10) + blanks(0x115F, 5) + blanks(0x1160, 5) + blanks(0xFFA0, 5) + blanks(0x034F, 5)
	u := What(login(evil), nil, "")
	if u.User != "git@github.comwithdeploy" {
		t.Errorf("user %q (%d runes)", u.User, utf8.RuneCountInString(u.User))
	}
	if title, _ := QuestionText(Question{Machine: "app", Key: "mine", Use: u}, "x"); title != "app · log in as git@github.comwithdeploy at an unknown host with mine" {
		t.Errorf("title %q", title)
	}
	// Only blanks: no name.
	if u := What(login(blanks(0x2800, 8)), nil, ""); u.User != "?" {
		t.Errorf("a user name of blanks: %q", u.User)
	}
	// A long name is cut, with a mark; blanks do not count.
	long := What(login(blanks(0x3164, 40)+strings.Repeat("a", 40)), nil, "")
	if long.User != strings.Repeat("a", 32)+"…" {
		t.Errorf("a long user name: %q (%d runes)", long.User, utf8.RuneCountInString(long.User))
	}
	if u := What(login(strings.Repeat("a", 32)+blanks(0x2800, 40)), nil, ""); u.User != strings.Repeat("a", 32) {
		t.Errorf("32 runes and blanks: %q", u.User)
	}
	// The namespace of a signature, the same.
	sig := func(ns string) []byte {
		return slices.Concat([]byte("SSHSIG"), sshStr([]byte(ns)), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
	}
	if u := What(sig("git"+blanks(0x2800, 3)+strings.Repeat("x", 60)), nil, ""); u.Namespace != "git"+strings.Repeat("x", 29)+"…" {
		t.Errorf("namespace %q", u.Namespace)
	}
	if u := What(sig("file"+blanks(0xFFA0, 30)), nil, ""); u.String() != "sign file data" {
		t.Errorf("namespace with blanks: %q", u)
	}
}

// bindFor is a session-bind's contents for host key signer over sid.
func bindFor(t *testing.T, signer ssh.Signer, sid []byte) []byte {
	sig, err := signer.Sign(rand.Reader, sid)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Concat(sshStr(signer.PublicKey().Marshal()), sshStr(sid), sshStr(ssh.Marshal(sig)), []byte{0})
}

func TestParseBind(t *testing.T) {
	_, host, _ := newKey(t, t.TempDir(), "host")
	sid := []byte("0123456789abcdef0123456789abcdef")
	b, err := ParseBind(bindFor(t, host, sid))
	if err != nil || string(b.SessionID) != string(sid) || b.Forwarded {
		t.Fatalf("%+v %v", b, err)
	}
	// Another key's signature, or another session id: refused.
	_, other, _ := newKey(t, t.TempDir(), "other")
	forged := bindFor(t, other, sid)
	copy(forged[4:], host.PublicKey().Marshal()) // the host's key, other's signature
	if _, err := ParseBind(forged); err == nil {
		t.Error("forged binding taken")
	}
	if _, err := ParseBind([]byte{0, 0}); err == nil {
		t.Error("junk taken")
	}
}

func TestCodes(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range words {
		if seen[w] {
			t.Errorf("word %q twice", w)
		}
		seen[w] = true
		for _, o := range words {
			if o != w && strings.HasPrefix(o, w) {
				t.Errorf("%q is a prefix of %q", w, o)
			}
		}
	}
	if len(words) != 256 {
		t.Errorf("%d words, want 256", len(words))
	}
	c := NewCode()
	if p := strings.Split(c, "-"); len(p) != 2 || !seen[p[0]] || !seen[p[1]] {
		t.Errorf("code %q", c)
	}
	if NormCode("  Cloud  FOX ") != "cloud-fox" || NormCode("cloud_fox") != "cloud-fox" {
		t.Error("NormCode")
	}

	var cs Codes
	if cs.Try("cloud-fox") != CodeNone {
		t.Error("no question: not none")
	}
	ch, end := cs.Open("cloud-fox")
	if cs.Try("cloud fox") != CodeOK || <-ch != Allow {
		t.Error("right code")
	}
	end()
	// 10m, then the code: allowed for the window.
	ch, end = cs.Open("cloud-fox")
	if cs.Try("10m Cloud fox") != CodeOKFor || <-ch != AllowFor {
		t.Error("code 10m")
	}
	end()
	// One wrong try is fine, the second denies.
	ch, end = cs.Open("blue-lamp")
	if cs.Try("blue-lmap") != CodeWrong || cs.Try("x") != CodeDenied || <-ch != Deny {
		t.Error("wrong codes")
	}
	if cs.Try("blue-lamp") != CodeNone {
		t.Error("after deny: still open")
	}
	end()
	// Ended: the code does nothing.
	_, end = cs.Open("red-fox")
	end()
	if cs.Try("red-fox") != CodeNone {
		t.Error("ended question answered")
	}
}

func TestAsker(t *testing.T) {
	q := Question{Machine: "app", Key: "github", Use: Use{Kind: UseSig, Namespace: "git"}}
	title, body := QuestionText(q, "cloud-fox")
	if title != "app · sign a git commit or tag with github" || body != "allow with:\nvmchamp-confirm cloud-fox" {
		t.Errorf("text: %q %q", title, body)
	}
	if title, _ := QuestionText(Question{Machine: "kekwl", Key: "id_ed25519_aur", Use: Use{Kind: UseOther}}, "x"); title != "kekwl · sign with id_ed25519_aur" {
		t.Errorf("title: %q", title)
	}
	// A notice with the words; the code answers.
	codes := &Codes{}
	noticed := make(chan string, 1)
	ended := make(chan bool, 4)
	shown := func() { ended <- true }
	a := &Asker{Codes: codes, NewCode: func() string { return "cloud-fox" },
		Notice: func(title, body string) (func(), bool) { noticed <- body; return shown, true }}
	done := make(chan Answer, 1)
	go func() { done <- a.Confirm(context.Background(), q) }()
	if b := <-noticed; !strings.Contains(b, "vmchamp-confirm cloud-fox") {
		t.Errorf("notice: %q", b)
	}
	if codes.Try("10m cloud-fox") != CodeOKFor {
		t.Error("code not taken")
	}
	if got := <-done; got != AllowFor {
		t.Errorf("by code: %v", got)
	}
	<-ended // answered: the notice is taken away
	// No answer until ctx ends: deny, and the notice goes.
	a.Notice = func(string, string) (func(), bool) { return shown, true }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if got := a.Confirm(ctx, q); got != Deny {
		t.Errorf("timeout: %v", got)
	}
	<-ended
	if codes.Try("cloud-fox") != CodeNone {
		t.Error("timed out, but its code is still taken")
	}
	// The notice reached nobody (no notification server, no terminal):
	// denied at once, not after the minute.
	a.Notice = func(string, string) (func(), bool) { return nil, false }
	start := time.Now()
	if got := a.Confirm(context.Background(), q); got != Deny || time.Since(start) > 5*time.Second {
		t.Errorf("nobody: %v after %v", got, time.Since(start))
	}
}

// The asker left (^C) before the answer: Confirm returns at once, the
// question stays open for the rest of its time, and its answer goes to
// Late; a newer question takes its place; without an answer it ends.
func TestAskerLeft(t *testing.T) {
	q := Question{Machine: "app", Key: "github", Use: Use{Kind: UseOther}}
	codes := &Codes{}
	type late struct {
		q   Question
		ans Answer
	}
	lates := make(chan late, 4)
	ended := make(chan bool, 4)
	var mu sync.Mutex
	var logs []string
	code := "cloud-fox"
	a := &Asker{Codes: codes, NewCode: func() string { return code },
		Notice: func(string, string) (func(), bool) { return func() { ended <- true }, true },
		Late:   func(q Question, ans Answer) { lates <- late{q, ans} },
		Log: func(f string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, fmt.Sprintf(f, args...))
		}}
	// gone is a question's context whose asker left right away.
	gone := func(wait time.Duration) context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		t.Cleanup(cancel)
		ctx, leave := context.WithCancelCause(ctx)
		leave(ErrAskerGone)
		return ctx
	}
	start := time.Now()
	if got := a.Confirm(gone(time.Minute), q); got != Deny || time.Since(start) > 5*time.Second {
		t.Fatalf("left: %v after %v, want Deny at once", got, time.Since(start))
	}
	select {
	case <-ended:
		t.Fatal("the notice of a question that is still open was taken away")
	default:
	}
	if got := codes.Try("cloud fox"); got != CodeOKLater {
		t.Fatalf("the code after the asker left: %q, want %q", got, CodeOKLater)
	}
	if l := <-lates; l.q != q || l.ans != Allow {
		t.Errorf("late answer: %+v", l)
	}
	<-ended
	// 10m after the asker left is still for the window.
	a.Confirm(gone(time.Minute), q)
	if got := codes.Try("10m cloud-fox"); got != CodeOKFor {
		t.Errorf("10m: %q", got)
	}
	if l := <-lates; l.ans != AllowFor {
		t.Errorf("late 10m: %+v", l)
	}
	<-ended
	// A newer question takes the place of the open one: the old code
	// answers nothing.
	a.Confirm(gone(time.Minute), q)
	code = "blue-lamp"
	done := make(chan Answer, 1)
	go func() { done <- a.Confirm(context.Background(), q) }()
	<-ended // the old question's notice
	for codes.Try("blue-lamp") == CodeNone {
		time.Sleep(time.Millisecond)
	}
	if got := <-done; got != Allow {
		t.Errorf("the newer question: %v", got)
	}
	<-ended
	// No answer in the rest of its time: over, nothing kept.
	a.Confirm(gone(30*time.Millisecond), q)
	<-ended
	if got := codes.Try("blue-lamp"); got != CodeNone {
		t.Errorf("after its time: %q", got)
	}
	// Not a left asker (the bridge ends, a plain cancel): no open question.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	cancel()
	a.Confirm(ctx, q)
	<-ended
	if got := codes.Try("blue-lamp"); got != CodeNone {
		t.Errorf("cancelled, not left: %q", got)
	}
	select {
	case l := <-lates:
		t.Errorf("a late answer nobody gave: %+v", l)
	default:
	}
	mu.Lock()
	defer mu.Unlock()
	if all := strings.Join(logs, "\n"); !strings.Contains(all, "left · its question stays open until ") || !strings.Contains(all, "a new one took its place") {
		t.Errorf("log:\n%s", all)
	}
}

// proxyFor serves a Proxy for machine app on a socket, its keys al.
func proxyFor(t *testing.T, up Upstream, al func() []Allowed, confirm func(context.Context, Question) Answer) (agent.ExtendedAgent, *Proxy, *[]string) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "m.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(sock); fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v", fi.Mode())
	}
	var mu sync.Mutex
	var logs []string
	px := &Proxy{Machine: "app", Upstream: up,
		Keys:    func() ([]Allowed, error) { return al(), nil },
		Confirm: confirm,
		HostName: func(pk ssh.PublicKey) string {
			return "github.com"
		},
		Log: func(f string, a ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(f, a...), "\n", " ")))
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	go px.Serve(ctx, l)
	t.Cleanup(cancel)
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return agent.NewClient(c), px, &logs
}

// The proxy lists and signs only the machine's keys, asks for those with
// Confirm and refuses everything else; the upstream agent keeps all keys.
func TestProxy(t *testing.T) {
	up := testAgent(t)
	dir := t.TempDir()
	_, mine, minePriv := newKey(t, dir, "mine")
	_, other, otherPriv := newKey(t, dir, "other")
	a, c, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: minePriv, Comment: "/home/me/.ssh/mine (secret path)"})
	a.Add(agent.AddedKey{PrivateKey: otherPriv, Comment: "other"})
	c.Close()

	confirmMine := false
	var asked []Question
	answer := Allow
	al := func() []Allowed {
		return []Allowed{{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: confirmMine}}
	}
	cl, px, logs := proxyFor(t, up, al, func(ctx context.Context, q Question) Answer {
		asked = append(asked, q)
		return answer
	})

	keys, err := cl.List()
	if err != nil || len(keys) != 1 || keys[0].Comment != "mine" || Fingerprint(keys[0]) != Fingerprint(mine.PublicKey()) {
		t.Fatalf("list: %v %v", keys, err)
	}
	data := []byte("signed-bytes")
	sig, err := cl.Sign(mine.PublicKey(), data)
	if err != nil || mine.PublicKey().Verify(data, sig) != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := cl.Sign(other.PublicKey(), data); err == nil {
		t.Error("signed with another machine's key")
	}
	// Nothing changes the agent through the proxy.
	if err := cl.Remove(mine.PublicKey()); err == nil {
		t.Error("remove")
	}
	if err := cl.RemoveAll(); err == nil {
		t.Error("remove all")
	}
	if err := cl.Lock([]byte("x")); err == nil {
		t.Error("lock")
	}
	_, _, extra := newKey(t, dir, "extra")
	if err := cl.Add(agent.AddedKey{PrivateKey: extra}); err == nil {
		t.Error("add")
	}
	if _, err := cl.Extension("other@example.com", nil); err == nil {
		t.Error("extension")
	}
	if ks, _ := up.Keys(); len(ks) != 2 {
		t.Errorf("upstream has %d keys", len(ks))
	}

	// Confirm: asked with the machine, the key and what for.
	confirmMine = true
	sshsig := slices.Concat([]byte("SSHSIG"), sshStr([]byte("git")), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
	if _, err := cl.Sign(mine.PublicKey(), sshsig); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != (Question{Machine: "app", Key: "mine", Use: Use{Kind: UseSig, Namespace: "git"}}) {
		t.Errorf("asked %+v", asked)
	}
	answer = Deny
	if _, err := cl.Sign(mine.PublicKey(), sshsig); err == nil {
		t.Error("denied, but signed")
	}
	// Allow 10 min: no question for that key until the window ends.
	// (After the gap that the denied question started.)
	now := time.Now().Add(GapMax)
	px.now = func() time.Time { return now }
	answer = AllowFor
	asked = nil
	cl.Sign(mine.PublicKey(), data)
	answer = Deny
	if _, err := cl.Sign(mine.PublicKey(), data); err != nil || len(asked) != 1 {
		t.Errorf("within the window: %v, asked %d", err, len(asked))
	}
	now = now.Add(AllowWindow + time.Second)
	if _, err := cl.Sign(mine.PublicKey(), data); err == nil {
		t.Error("after the window: not asked")
	}
	for _, l := range *logs {
		if strings.Contains(l, "signed-bytes") || strings.Contains(l, "secret path") {
			t.Errorf("log has data: %q", l)
		}
	}
}

// The user's case of 2026-12-14: a program asks, the user reads the
// notice, ends the program with ^C to type the words in the same shell,
// and runs it again. The proxy sees the program leave (the question no
// longer blocks the next for ConfirmWait), the answer is kept for the next
// use of the same kind with that key, once, for CarryWindow.
func TestProxyCarry(t *testing.T) {
	up := testAgent(t)
	dir := t.TempDir()
	_, mine, minePriv := newKey(t, dir, "mine")
	_, two, twoPriv := newKey(t, dir, "two")
	a, c, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: minePriv})
	a.Add(agent.AddedKey{PrivateKey: twoPriv})
	c.Close()
	al := func() []Allowed {
		return []Allowed{
			{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: true},
			{Record: Record{Name: "two", Fingerprint: Fingerprint(two.PublicKey())}, Confirm: true},
		}
	}
	codes := &Codes{}
	asked := make(chan string, 8)
	n := 0
	ask := &Asker{Codes: codes,
		NewCode: func() string { n++; return fmt.Sprintf("code-%d", n) },
		Notice:  func(title, body string) (func(), bool) { asked <- body; return nil, true }}
	sock := filepath.Join(shortDir(t), "m.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logs []string
	px := &Proxy{Machine: "app", Upstream: up, Confirm: ask.Confirm, ConfirmWait: 30 * time.Second,
		Keys: func() ([]Allowed, error) { return al(), nil },
		Log: func(f string, a ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, fmt.Sprintf(f, a...))
		}}
	ask.Late, ask.Log = px.Late, px.Log
	now := time.Now()
	var clock sync.Mutex
	px.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	later := func(d time.Duration) { clock.Lock(); now = now.Add(d); clock.Unlock() }
	// gap lets the gap pass that the last question, not allowed, started
	// once the proxy saw its asker leave.
	gap := func(d time.Duration) { px.ask.Lock(); px.ask.Unlock(); later(d) }
	ctx, cancel := context.WithCancel(context.Background())
	go px.Serve(ctx, l)
	t.Cleanup(cancel)
	dial := func() (agent.ExtendedAgent, net.Conn) {
		t.Helper()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return agent.NewClient(c), c
	}
	data := []byte("signed-bytes")
	// askAndLeave signs with key until the question is out, then ^C.
	askAndLeave := func(key ssh.PublicKey, data []byte) string {
		t.Helper()
		cl, c := dial()
		go cl.Sign(key, data)
		var body string
		select {
		case body = <-asked:
		case <-time.After(10 * time.Second):
			t.Fatal("no question (the one before still blocks?)")
		}
		c.Close()
		return strings.TrimPrefix(body, "allow with:\nvmchamp-confirm ")
	}
	// try answers the open question once the proxy saw its asker leave.
	try := func(code, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
			codes.mu.Lock()
			left := codes.cur != nil && codes.cur.code == code && codes.cur.left
			codes.mu.Unlock()
			if left {
				got = codes.Try(code)
				break
			}
		}
		if got != want {
			t.Fatalf("code %s: %q, want %q", code, got, want)
		}
	}
	// sign is a full try: whether it signed, within the test's patience.
	sign := func(key ssh.PublicKey, data []byte) bool {
		t.Helper()
		cl, c := dial()
		defer c.Close()
		done := make(chan error, 1)
		go func() { _, err := cl.Sign(key, data); done <- err }()
		select {
		case err := <-done:
			return err == nil
		case <-asked:
			return false // a new question: not carried
		case <-time.After(10 * time.Second):
			t.Fatal("sign hangs without a question")
			return false
		}
	}
	// waitLog waits until the bridge log has part n times.
	waitLog := func(part string, n int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
			mu.Lock()
			all := strings.Join(logs, "\n")
			mu.Unlock()
			if strings.Count(all, part) >= n {
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("no %d %q in the log:\n%s", n, part, strings.Join(logs, "\n"))
	}

	// Run, ^C, the words, run again: signed without a new question. Once.
	code := askAndLeave(mine.PublicKey(), data)
	try(code, CodeOKLater)
	waitLog("the next one within 2m needs no question", 1)
	if !sign(mine.PublicKey(), data) {
		t.Fatal("the answer after ^C did not carry over to the next try")
	}
	waitLog("no question: allowed by the answer after the last try", 1)
	if sign(mine.PublicKey(), data) {
		t.Fatal("the carried answer allowed a second use")
	}
	// (That second try left a question open: the next one replaces it.)
	gap(GapMax)

	// Another key, another kind of use: not carried.
	code = askAndLeave(mine.PublicKey(), data)
	try(code, CodeOKLater)
	waitLog("the next one within 2m needs no question", 2)
	if sign(two.PublicKey(), data) {
		t.Fatal("carried over to another key")
	}
	gap(GapMin) // not past the carried answer's time
	sshsig := slices.Concat([]byte("SSHSIG"), sshStr([]byte("git")), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
	if sign(mine.PublicKey(), sshsig) {
		t.Fatal("an answer for one use carried over to another (a git signature)")
	}
	if !sign(mine.PublicKey(), data) {
		t.Fatal("the answer is gone though nothing used it")
	}

	// It expires.
	gap(GapMax)
	code = askAndLeave(mine.PublicKey(), data)
	try(code, CodeOKLater)
	waitLog("the next one within 2m needs no question", 3)
	later(CarryWindow + time.Second)
	if sign(mine.PublicKey(), data) {
		t.Fatal("carried over after its time")
	}
	gap(GapMax)

	// A question whose asker left does not hold up the next one (it
	// did, for ConfirmWait), and another machine's proxy has no part in
	// it: the answer is in this Proxy only.
	askAndLeave(mine.PublicKey(), data)
	gap(GapMax)
	start := time.Now()
	askAndLeave(mine.PublicKey(), data)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the next question came after %v", d)
	}
	other := &Proxy{Machine: "other"}
	if other.takeCarry("mine", Use{Kind: UseOther}) {
		t.Error("another machine has the answer")
	}
	waitLog("not signed: the asking program left before an answer", 1)
	mu.Lock()
	defer mu.Unlock()
	for _, l := range logs {
		if strings.Contains(l, "signed-bytes") {
			t.Errorf("log has data: %q", l)
		}
	}
}

// A checked session binding names the login's host in the question.
func TestProxyBind(t *testing.T) {
	up := testAgent(t)
	dir := t.TempDir()
	_, mine, minePriv := newKey(t, dir, "mine")
	_, host, _ := newKey(t, dir, "host")
	a, c, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: minePriv})
	c.Close()
	var asked []Question
	al := func() []Allowed {
		return []Allowed{{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: true}}
	}
	cl, _, _ := proxyFor(t, up, al, func(ctx context.Context, q Question) Answer { asked = append(asked, q); return Allow })
	sid := []byte("0123456789abcdef0123456789abcdef")
	if _, err := cl.Extension("session-bind@openssh.com", bindFor(t, host, sid)); err != nil {
		t.Fatal(err)
	}
	login := slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte("git")), sshStr([]byte("ssh-connection")), sshStr([]byte("publickey")), []byte{1}, sshStr([]byte("ssh-ed25519")), sshStr(mine.PublicKey().Marshal()))
	if _, err := cl.Sign(mine.PublicKey(), login); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Use.String() != "log in as git@github.com" {
		t.Errorf("asked %+v", asked)
	}
	// The same login as OpenSSH 8.9 and later sign it (hostbound): the
	// same title. One that names another host key than the binding: no
	// login, no host.
	if _, err := cl.Sign(mine.PublicKey(), hostboundLogin(sid, "git", mine.PublicKey(), host.PublicKey())); err != nil {
		t.Fatal(err)
	}
	if title, _ := QuestionText(asked[len(asked)-1], "x"); len(asked) != 2 || title != "app · log in as git@github.com with mine" {
		t.Errorf("hostbound: asked %+v, title %q", asked, title)
	}
	// A forged binding is refused.
	_, other, _ := newKey(t, dir, "other")
	forged := bindFor(t, other, sid)
	copy(forged[4:], host.PublicKey().Marshal())
	if _, err := cl.Extension("session-bind@openssh.com", forged); err == nil {
		t.Error("forged binding taken")
	}
}

// Load puts a key in with ssh-add, refuses a swapped .pub, and takes a
// private key swapped under its old .pub out again.
func TestLoad(t *testing.T) {
	if _, err := exec.LookPath("ssh-add"); err != nil {
		t.Skip("no ssh-add")
	}
	up := testAgent(t)
	dir := t.TempDir()
	path, signer, _ := newKey(t, dir, "k")
	rec := Record{Name: "k", Path: path, Fingerprint: Fingerprint(signer.PublicKey())}
	ctx := context.Background()
	if err := up.Load(ctx, rec, []Record{rec}, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !up.Loaded()[rec.Fingerprint] {
		t.Fatal("not loaded")
	}
	if err := up.Unload(rec.Fingerprint); err != nil || up.Loaded()[rec.Fingerprint] {
		t.Fatalf("unload: %v", err)
	}
	// A refused path is not loaded.
	if err := up.Load(ctx, rec, []Record{rec}, func(string) error { return errors.New("in a mount") }, nil, nil, nil); err == nil {
		t.Error("refused path loaded")
	}
	// Another .pub: refused before ssh-add.
	other := filepath.Join(t.TempDir(), "o")
	_, osigner, _ := newKey(t, filepath.Dir(other), "o")
	os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(osigner.PublicKey()), 0o644)
	if err := up.Load(ctx, rec, []Record{rec}, nil, nil, nil, nil); !errors.Is(err, ErrReplaced) {
		t.Errorf("swapped .pub: %v", err)
	}
	// The private key swapped, the old .pub kept: taken out again.
	os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o644)
	ob, _ := os.ReadFile(filepath.Join(filepath.Dir(other), "o"))
	os.WriteFile(path, ob, 0o600)
	if err := up.Load(ctx, rec, []Record{rec}, nil, nil, nil, nil); !errors.Is(err, ErrReplaced) {
		t.Errorf("swapped key: %v", err)
	}
	if ks, _ := up.Keys(); len(ks) != 0 {
		t.Errorf("the swapped key stayed: %d keys", len(ks))
	}
}
