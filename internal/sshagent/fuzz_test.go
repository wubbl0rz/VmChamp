package sshagent

// Fuzz targets of what a machine sends its ssh agent proxy (raw agent
// protocol frames, sign data, session bindings, typed code words) and of
// the key records file; from the check before the release after
// v0.1.0-beta.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// fuzzKey is the ed25519 key of seed byte b: the same in every worker.
func fuzzKey(b byte) (ed25519.PrivateKey, ssh.Signer) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, ed25519.SeedSize))
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		panic(err)
	}
	return priv, s
}

// fuzzText fails unless s is what a question or a log line may show: one
// line of valid UTF-8, printable runes only (no control, escape or format
// characters), within max bytes.
func fuzzText(t *testing.T, what, s string, max int) {
	t.Helper()
	if len(s) > max {
		t.Fatalf("%s: %d bytes: %q", what, len(s), s)
	}
	if !utf8.ValidString(s) {
		t.Fatalf("%s: not UTF-8: %q", what, s)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			t.Fatalf("%s: %U in %q", what, r, s)
		}
	}
}

// fuzzSigData is SSHSIG sign data in namespace ns.
func fuzzSigData(ns string) []byte {
	return slices.Concat([]byte("SSHSIG"), sshStr([]byte(ns)), sshStr(nil), sshStr([]byte("sha512")), sshStr(make([]byte, 64)))
}

// fuzzLoginData is the sign data of a publickey login of user in the
// session sid.
func fuzzLoginData(sid []byte, user string, key ssh.PublicKey) []byte {
	return slices.Concat(sshStr(sid), []byte{50}, sshStr([]byte(user)), sshStr([]byte("ssh-connection")),
		sshStr([]byte("publickey")), []byte{1}, sshStr([]byte(key.Type())), sshStr(key.Marshal()))
}

// fuzzBind is a session-bind@openssh.com contents: host signs sid.
func fuzzBind(host ssh.Signer, sid []byte, forwarded bool) []byte {
	sig, err := host.Sign(nil, sid)
	if err != nil {
		panic(err)
	}
	fwd := byte(0)
	if forwarded {
		fwd = 1
	}
	return slices.Concat(sshStr(host.PublicKey().Marshal()), sshStr(sid), sshStr(ssh.Marshal(sig)), []byte{fwd})
}

// FuzzWhat: whatever sign data a machine sends, the use the question
// shows is one of the three kinds, its names are printable words of at
// most maxField runes, the host is only ever the checked one and only for
// data of the bound session, and What agrees with an independent reading
// of the two formats (x/crypto's Unmarshal).
func FuzzWhat(f *testing.F) {
	_, key := fuzzKey(1)
	sid := bytes.Repeat([]byte{7}, 32)
	for _, d := range [][]byte{
		fuzzSigData("git"), fuzzSigData("file"), fuzzSigData("g\x1b[31mit\n"), fuzzSigData(strings.Repeat("n", 200)), fuzzSigData(""),
		fuzzLoginData(sid, "git", key.PublicKey()), fuzzLoginData(sid, "ro\x1b]0;x\x07ot\r\n", key.PublicKey()),
		fuzzLoginData(nil, "\u202egit", key.PublicKey()), fuzzLoginData(sid, strings.Repeat("\xff", 70), key.PublicKey()),
		append(fuzzSigData("git"), 0), []byte("SSHSIG"), {0xff, 0xff, 0xff, 0xff, 50}, nil, []byte("hello"),
	} {
		f.Add(d, sid, true)
		f.Add(d, []byte(nil), false)
	}
	f.Fuzz(func(t *testing.T, data, sid []byte, bound bool) {
		const host = "github.com"
		if !bound {
			sid = nil
		} else if sid == nil {
			sid = []byte{}
		}
		u := What(data, sid, host)
		for what, s := range map[string]string{"namespace": u.Namespace, "user": u.User} {
			fuzzText(t, what, s, 4*maxField+len("…"))
			if n := utf8.RuneCountInString(s); n > maxField+1 || strings.ContainsFunc(s, unicode.IsSpace) {
				t.Fatalf("%s %q: %d runes, or a space", what, s, n)
			}
		}
		fuzzText(t, "String", u.String(), 400)
		fuzzText(t, "With", u.With("github"), 400)
		title, body := QuestionText(Question{Machine: "m1", Key: "github", Use: u}, "able-acid")
		fuzzText(t, "title", title, 400)
		// The command has a line of its own: one line end is the body's own.
		fuzzText(t, "body", strings.Replace(body, "\n", " ", 1), 100)

		var sig struct{ Namespace, Reserved, Hash, H string }
		isSig := bytes.HasPrefix(data, []byte("SSHSIG")) && ssh.Unmarshal(data[6:], &sig) == nil
		var login struct {
			Session []byte
			Type    byte
			User    string
			Service string
			Method  string
			HasSig  byte
			Rest    []byte `ssh:"rest"`
		}
		isLogin := !isSig && ssh.Unmarshal(data, &login) == nil && login.Type == 50 && login.Method == "publickey" && login.HasSig == 1
		switch u.Kind {
		case UseSig:
			if !isSig || u.Namespace != printable([]byte(sig.Namespace)) || u.User != "" || u.Host != "" {
				t.Fatalf("%q: %+v, read apart as a signature: %v %q", data, u, isSig, sig.Namespace)
			}
		case UseLogin:
			if !isLogin || u.User != printable([]byte(login.User)) || u.Namespace != "" {
				t.Fatalf("%q: %+v, read apart as a login: %v %q", data, u, isLogin, login.User)
			}
			if want := sid != nil && bytes.Equal(login.Session, sid); want != (u.Host == host) || !want && u.Host != "" {
				t.Fatalf("%q in session %q: host %q", data, sid, u.Host)
			}
		case UseOther:
			if isSig || isLogin || u != (Use{Kind: UseOther}) {
				t.Fatalf("%q: %+v, read apart: signature %v, login %v", data, u, isSig, isLogin)
			}
		default:
			t.Fatalf("%q: kind %q", data, u.Kind)
		}
	})
}

// FuzzParseBind: a binding ParseBind accepts has a session id of 1 to 64
// bytes that its host key signed (checked apart), ends with the one
// forwarding byte, and does not pass for another session id; an error
// is plain printable text.
func FuzzParseBind(f *testing.F) {
	_, host := fuzzKey(9)
	_, other := fuzzKey(8)
	sid := bytes.Repeat([]byte{7}, 32)
	good := fuzzBind(host, sid, false)
	f.Add(good)
	f.Add(fuzzBind(host, sid, true))
	f.Add(fuzzBind(host, []byte{1}, false))
	f.Add(fuzzBind(host, bytes.Repeat([]byte{1}, 65), false))
	f.Add(fuzzBind(host, nil, false))
	f.Add(good[:len(good)-1])
	f.Add(append(slices.Clone(good), 0))
	osig, _ := other.Sign(nil, sid)
	f.Add(slices.Concat(sshStr(host.PublicKey().Marshal()), sshStr(sid), sshStr(ssh.Marshal(osig)), []byte{0}))
	f.Add(slices.Concat(sshStr([]byte("x")), sshStr(sid), sshStr(ssh.Marshal(osig)), []byte{0}))
	f.Add(slices.Concat(sshStr(sshStr([]byte("evil\x1b[31m\r\n"))), sshStr(sid), sshStr(nil), []byte{0}))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, contents []byte) {
		b, err := ParseBind(slices.Clone(contents))
		if err != nil {
			fuzzText(t, "error", err.Error(), 600)
			if b.HostKey != nil || b.SessionID != nil {
				t.Fatalf("error %v with a binding", err)
			}
			return
		}
		var m struct {
			HostKey, Sid, Sig []byte
			Fwd               byte
		}
		if err := ssh.Unmarshal(contents, &m); err != nil {
			t.Fatalf("%q accepted, read apart: %v", contents, err)
		}
		if len(b.SessionID) < 1 || len(b.SessionID) > 64 || !bytes.Equal(b.SessionID, m.Sid) || b.Forwarded != (m.Fwd != 0) {
			t.Fatalf("%q: session id %q, forwarded %v", contents, b.SessionID, b.Forwarded)
		}
		var sig ssh.Signature
		if err := ssh.Unmarshal(m.Sig, &sig); err != nil {
			t.Fatalf("%q accepted, its signature: %v", contents, err)
		}
		if err := b.HostKey.Verify(m.Sid, &sig); err != nil {
			t.Fatalf("%q accepted, but: %v", contents, err)
		}
		fuzzText(t, "host", "host key "+shortFP(Fingerprint(b.HostKey)), 64)
		// The same signature under another session id.
		sid2 := slices.Clone(m.Sid)
		sid2[0] ^= 1
		forged := slices.Concat(sshStr(m.HostKey), sshStr(sid2), sshStr(m.Sig), []byte{m.Fwd})
		if _, err := ParseBind(forged); err == nil {
			t.Fatalf("%q: its signature passes for the session id %q too", contents, sid2)
		}
	})
}

// fuzzUp is the fake of vmchamp's agent (Upstream) of a fuzz process: an
// agent on a socket that holds three keys and notes every request that
// reaches it.
type fuzzUp struct {
	agent.ExtendedAgent
	mu  sync.Mutex
	got []string // "list", "sign FINGERPRINT", "signed", or what must never come
}

func (u *fuzzUp) note(s string) {
	u.mu.Lock()
	u.got = append(u.got, s)
	u.mu.Unlock()
}

func (u *fuzzUp) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	got := u.got
	u.got = nil
	return got
}

func (u *fuzzUp) List() ([]*agent.Key, error) { u.note("list"); return u.ExtendedAgent.List() }
func (u *fuzzUp) Sign(k ssh.PublicKey, d []byte) (*ssh.Signature, error) {
	return u.SignWithFlags(k, d, 0)
}
func (u *fuzzUp) SignWithFlags(k ssh.PublicKey, d []byte, fl agent.SignatureFlags) (*ssh.Signature, error) {
	u.note("sign " + Fingerprint(k))
	sig, err := u.ExtendedAgent.SignWithFlags(k, d, fl)
	if err == nil {
		u.note("signed")
	}
	return sig, err
}
func (u *fuzzUp) Add(agent.AddedKey) error   { u.note("add"); return errors.New("no") }
func (u *fuzzUp) Remove(ssh.PublicKey) error { u.note("remove"); return errors.New("no") }
func (u *fuzzUp) RemoveAll() error           { u.note("remove all"); return errors.New("no") }
func (u *fuzzUp) Lock([]byte) error          { u.note("lock"); return errors.New("no") }
func (u *fuzzUp) Unlock([]byte) error        { u.note("unlock"); return errors.New("no") }
func (u *fuzzUp) Extension(typ string, _ []byte) ([]byte, error) {
	u.note("extension " + typ)
	return nil, agent.ErrExtensionUnsupported
}

// startFuzzUp serves a fuzzUp with the keys of seeds on Upstream's socket
// in a short dir (a socket's path takes 108 bytes).
func startFuzzUp(f *testing.F, seeds ...byte) (Upstream, *fuzzUp) {
	dir, err := os.MkdirTemp("", "sa")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { os.RemoveAll(dir) })
	ring := agent.NewKeyring().(agent.ExtendedAgent)
	for _, s := range seeds {
		priv, _ := fuzzKey(s)
		if err := ring.Add(agent.AddedKey{PrivateKey: priv, Comment: fmt.Sprintf("/home/me/.ssh/key%d me@host", s)}); err != nil {
			f.Fatal(err)
		}
	}
	up := Upstream{Dir: dir}
	l, err := net.Listen("unix", up.Sock())
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { l.Close() })
	fu := &fuzzUp{ExtendedAgent: ring}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				agent.ServeAgent(fu, c)
			}()
		}
	}()
	return up, fu
}

// fuzzWire is what the agent client writes for the request do makes.
func fuzzWire(do func(agent.ExtendedAgent)) []byte {
	var b bytes.Buffer
	do(agent.NewClient(struct {
		io.Reader
		io.Writer
	}{bytes.NewReader(nil), &b}))
	return b.Bytes()
}

// fuzzFrame is a frame of the agent protocol.
func fuzzFrame(payload ...[]byte) []byte { return sshStr(slices.Concat(payload...)) }

// maxFrame is x/crypto's bound of a request (its maxAgentResponseBytes).
const maxFrame = 16 << 20

// FuzzServeConn: whatever bytes a machine writes to its agent socket,
// the proxy answers each whole frame once, with well formed frames; the
// agent behind it only ever gets "list" and "sign", and a sign only for
// a request the machine sent with a key of its own, none for a key that
// asks first when the answer was no (and never without a question); the
// keys it lists are its own, under their names; questions and log lines
// are plain printable text; and a length field allocates nothing near
// what it claims (a frame beyond x/crypto's 16 MiB: nothing at all).
func FuzzServeConn(f *testing.F) {
	const free, ask, foreign, hostSeed = 1, 2, 3, 9
	up, fu := startFuzzUp(f, free, ask, foreign)
	// x/crypto's agent server logs each refusal with the standard logger.
	old := log.Writer()
	log.SetOutput(io.Discard)
	f.Cleanup(func() { log.SetOutput(old) })
	_, freeKey := fuzzKey(free)
	_, askKey := fuzzKey(ask)
	_, foreignKey := fuzzKey(foreign)
	_, hostKey := fuzzKey(hostSeed)
	keys := []Allowed{
		{Record: Record{Name: "free", Path: "/k/free", Fingerprint: Fingerprint(freeKey.PublicKey())}},
		{Record: Record{Name: "ask", Path: "/k/ask", Fingerprint: Fingerprint(askKey.PublicKey())}, Confirm: true},
	}
	names := map[string]string{string(freeKey.PublicKey().Marshal()): "free", string(askKey.PublicKey().Marshal()): "ask"}

	sid := bytes.Repeat([]byte{7}, 32)
	list := fuzzWire(func(a agent.ExtendedAgent) { a.List() })
	sign := func(k ssh.Signer, data []byte) []byte {
		return fuzzWire(func(a agent.ExtendedAgent) { a.Sign(k.PublicKey(), data) })
	}
	bind := fuzzWire(func(a agent.ExtendedAgent) {
		a.Extension("session-bind@openssh.com", fuzzBind(hostKey, sid, false))
	})
	newPriv, newKey := fuzzKey(4)
	seeds := [][]byte{
		list,
		sign(freeKey, fuzzSigData("git")),
		sign(askKey, fuzzSigData("git")),
		sign(foreignKey, fuzzSigData("git")),
		sign(newKey, []byte("x")),
		slices.Concat(bind, sign(askKey, fuzzLoginData(sid, "git", askKey.PublicKey())), list),
		slices.Concat(bind, sign(freeKey, fuzzLoginData(sid, "ro\x1b[31mot\n", freeKey.PublicKey()))),
		slices.Concat(sign(askKey, []byte("a")), sign(askKey, []byte("b")), sign(foreignKey, []byte("c")), sign(freeKey, nil)),
		fuzzWire(func(a agent.ExtendedAgent) {
			a.SignWithFlags(freeKey.PublicKey(), []byte("x"), agent.SignatureFlagRsaSha512)
		}),
		fuzzWire(func(a agent.ExtendedAgent) { a.Add(agent.AddedKey{PrivateKey: newPriv, Comment: "new"}) }),
		fuzzWire(func(a agent.ExtendedAgent) {
			a.Add(agent.AddedKey{PrivateKey: newPriv, LifetimeSecs: 5, ConfirmBeforeUse: true})
		}),
		fuzzWire(func(a agent.ExtendedAgent) { a.Remove(freeKey.PublicKey()) }),
		fuzzWire(func(a agent.ExtendedAgent) { a.RemoveAll() }),
		fuzzWire(func(a agent.ExtendedAgent) { a.Lock([]byte("pw")) }),
		fuzzWire(func(a agent.ExtendedAgent) { a.Unlock([]byte("pw")) }),
		fuzzWire(func(a agent.ExtendedAgent) { a.Extension("query", nil) }),
		fuzzWire(func(a agent.ExtendedAgent) { a.Extension("session-bind@openssh.com", []byte("x\x1b[2J")) }),
		fuzzFrame([]byte{20}, sshStr([]byte("/usr/lib/evil.so")), sshStr([]byte("pin"))), // add smartcard key
		fuzzFrame([]byte{1}), fuzzFrame([]byte{9}), fuzzFrame([]byte{255}),
		{0xff, 0xff, 0xff, 0xff, 11}, // a frame of 4 GiB
		{0x01, 0x00, 0x00, 0x01, 11}, // one byte over the bound
		{0x01, 0x00, 0x00, 0x00, 11}, // the bound, and no more bytes
		{0, 0, 0, 0},                 // an empty frame
		fuzzFrame([]byte{13}, []byte{0xff, 0xff, 0xff, 0xf0}, []byte("key")), // a key of 4 GiB in a short frame
		list[:3], nil,
	}
	for _, s := range seeds {
		for ans := range uint8(3) {
			f.Add(s, ans)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, ans uint8) {
		answer := Answer(ans % 3)
		fu.take()
		var questions []Question
		var logs []string
		p := &Proxy{
			Machine:  "m1",
			Upstream: up,
			Keys:     func() ([]Allowed, error) { return keys, nil },
			Confirm: func(_ context.Context, q Question) Answer {
				questions = append(questions, q)
				return answer
			},
			HostName: func(pk ssh.PublicKey) string {
				if bytes.Equal(pk.Marshal(), hostKey.PublicKey().Marshal()) {
					return "github.com"
				}
				return ""
			},
			Log: func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
		}

		// The whole frames of data, as the protocol frames them, and the
		// sign requests among them by key.
		frames, tooBig := 0, false
		signsFor := map[string]int{}
		for rest := data; len(rest) >= 4; {
			n := binary.BigEndian.Uint32(rest)
			if n == 0 || n > maxFrame {
				tooBig = n > maxFrame
				break
			}
			if uint64(n) > uint64(len(rest)-4) {
				break
			}
			msg := rest[4 : 4+n]
			rest = rest[4+n:]
			frames++
			if msg[0] != 13 {
				continue
			}
			if blob, _, ok := sshString(msg[1:]); ok {
				signsFor[names[string(blob)]]++
			}
		}
		if frames > 64 {
			return // each is a connection to the agent: slow, nothing new
		}

		var out bytes.Buffer
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		p.ServeConn(context.Background(), struct {
			io.Reader
			io.Writer
		}{bytes.NewReader(data), &out})
		runtime.ReadMemStats(&after)
		got := fu.take()

		// A frame may be read into its claimed size (x/crypto: up to
		// maxFrame, the last one only: the others were sent in full),
		// never more; one beyond that into nothing.
		limit := uint64(2<<20) + uint64(frames)*(256<<10) + 64*uint64(len(data))
		if !tooBig {
			limit += maxFrame
		}
		if alloc := after.TotalAlloc - before.TotalAlloc; alloc > limit {
			t.Fatalf("%d bytes allocated for %d bytes of input in %d frames (limit %d)", alloc, len(data), frames, limit)
		}

		// The answers: one per whole frame, each a known kind.
		answers, signed := 0, 0
		for rest := out.Bytes(); len(rest) > 0; answers++ {
			msg, r, ok := sshString(rest)
			if !ok || len(msg) == 0 {
				t.Fatalf("answer %d is no frame: %q", answers, rest)
			}
			rest = r
			switch msg[0] {
			case 5, 6, 28: // failure, success, extension failure
			case 2: // protocol 1's identities: none
				if string(msg) != "\x02\x00\x00\x00\x00" {
					t.Fatalf("protocol 1 identities answer %q", msg)
				}
			case 14:
				signed++
			case 12:
				if len(msg) < 5 {
					t.Fatalf("identities answer %q", msg)
				}
				n, ks := binary.BigEndian.Uint32(msg[1:]), msg[5:]
				for range n {
					blob, r, ok := sshString(ks)
					comment, r2, ok2 := sshString(r)
					if !ok || !ok2 {
						t.Fatalf("identities answer %q", msg)
					}
					ks = r2
					if name := names[string(blob)]; name == "" || string(comment) != name {
						t.Fatalf("listed the key %q as %q", blob, comment)
					}
				}
				if len(ks) != 0 || n > uint32(len(keys)) {
					t.Fatalf("identities answer %q", msg)
				}
			default:
				t.Fatalf("answer of type %d: %q", msg[0], msg)
			}
		}
		if answers != frames {
			t.Fatalf("%d answers to %d frames", answers, frames)
		}

		// What reached the agent behind the proxy.
		reached := map[string]int{}
		for _, g := range got {
			switch g {
			case "list":
			case "signed":
				reached["signed"]++
			case "sign " + keys[0].Fingerprint:
				reached["free"]++
			case "sign " + keys[1].Fingerprint:
				reached["ask"]++
			default:
				t.Fatalf("the agent got %q (all: %q)", g, got)
			}
		}
		if reached["free"] > signsFor["free"] || reached["ask"] > signsFor["ask"] {
			t.Fatalf("the agent signed %v, the machine asked for %v", reached, signsFor)
		}
		if signed != reached["signed"] || signed > reached["free"]+reached["ask"] {
			t.Fatalf("%d signatures answered, %v made", signed, reached)
		}
		if reached["ask"] > 0 && (answer == Deny || len(questions) == 0) {
			t.Fatalf("signed %d times with the key that asks first: answer %d, %d questions", reached["ask"], answer, len(questions))
		}
		if answer == Allow && reached["ask"] > len(questions) {
			t.Fatalf("signed %d times with the key that asks first on %d questions", reached["ask"], len(questions))
		}
		if len(questions) > signsFor["ask"] {
			t.Fatalf("%d questions for %d requests", len(questions), signsFor["ask"])
		}

		for _, q := range questions {
			if q.Machine != "m1" || q.Key != "ask" {
				t.Fatalf("question %+v", q)
			}
			if h := q.Use.Host; h != "" && h != "github.com" && !strings.HasPrefix(h, "host key SHA256:") {
				t.Fatalf("question with the host %q", h)
			}
			title, body := QuestionText(q, "able-acid")
			fuzzText(t, "title", title, 400)
			// The command has a line of its own: one line end is the body's own.
			fuzzText(t, "body", strings.Replace(body, "\n", " ", 1), 100)
		}
		for _, l := range logs {
			fuzzText(t, "log line", l, 1000)
		}
	})
}

// FuzzCodes: whatever a machine types as code words, a question is
// allowed only by its own two words (in that order), allowed for the
// window only with the window's word, denied after MaxTries wrong tries,
// answered once, and over after its answer.
func FuzzCodes(f *testing.F) {
	for _, s := range []string{
		"able-acid", "Able Acid", "able_acid", "10m able acid", "10m-able-acid\n", "able\tacid", "acid-able", "able", "",
		"x\nable-acid", "x\ny\nable-acid", "able-acid\nable-acid", "ableacid", "able--acid", " able - acid ", "10m\nable-acid",
		"able-acid-10m", "\x1b[31mable-acid", "able-acid\x00", "ABLE-ACİD", "10m-10m-able-acid", "able-acid-x",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, typed string) {
		const code = "able-acid"
		if n := NormCode(typed); NormCode(n) != n {
			t.Fatalf("NormCode(%q) = %q, again %q", typed, n, NormCode(n))
		}
		var c Codes
		if got := c.Try(typed); got != CodeNone {
			t.Fatalf("no question, Try(%q) = %q", typed, got)
		}
		done, end := c.Open(code)
		defer end()
		wrong, over := 0, false
		for _, line := range strings.Split(typed, "\n") {
			got := c.Try(line)
			if over {
				if got != CodeNone {
					t.Fatalf("after the answer, Try(%q) = %q", line, got)
				}
				continue
			}
			low := strings.ToLower(line)
			i := strings.Index(low, "able")
			words := i >= 0 && strings.Contains(low[i+4:], "acid")
			var want Answer
			switch got {
			case CodeOK:
				want = Allow
				if j := strings.Index(low, ForWindow); !words || j >= 0 && j < i {
					t.Fatalf("Try(%q) = %q", line, got)
				}
			case CodeOKFor:
				want = AllowFor
				if j := strings.Index(low, ForWindow); !words || j < 0 || j > i {
					t.Fatalf("Try(%q) = %q", line, got)
				}
			case CodeDenied:
				want = Deny
				if wrong++; wrong != MaxTries {
					t.Fatalf("denied after %d wrong tries", wrong)
				}
			case CodeWrong:
				if wrong++; wrong >= MaxTries {
					t.Fatalf("%d wrong tries and not denied", wrong)
				}
				if line == code || line == ForWindow+"-"+code || line == "Able Acid" {
					t.Fatalf("Try(%q) = %q", line, got)
				}
				continue
			default:
				t.Fatalf("Try(%q) = %q", line, got)
			}
			over = true
			select {
			case a := <-done:
				if a != want {
					t.Fatalf("Try(%q) = %q, the question got %d", line, got, a)
				}
			default:
				t.Fatalf("Try(%q) = %q, the question got no answer", line, got)
			}
		}
		select {
		case a := <-done:
			t.Fatalf("one more answer: %d", a)
		default:
		}
	})
}

// FuzzRecords: whatever a record file holds, Get reads it or fails; a
// record it reads has an absolute, clean path and a SHA256 fingerprint,
// is the one All lists, and reads back the same once written (Put); and
// no name, checked or not, writes outside the records' dir.
func FuzzRecords(f *testing.F) {
	for _, s := range []string{
		"# vmchamp auth ssh\npath = \"/home/me/.ssh/github\"\nfingerprint = \"SHA256:Xk3fA1b2\"\n",
		"path = \"x\"\nfingerprint = \"SHA256:x\"\n", "path = \"/a/../b\"\nfingerprint = \"SHA256:x\"\n",
		"path = \"/a\"\nfingerprint = \"MD5:x\"\n", "path = 1\nfingerprint = true\n", "path = \"/a\\u001b[31m\\n\"\nfingerprint = \"SHA256:\\u0000\"\n",
		"path = '/a'\nfingerprint = 'SHA256:x'\npath = '/b'\n", "", "\x00", "path = \"/a\"", "[x]\npath = \"/a\"\nfingerprint = \"SHA256:x\"\n",
	} {
		f.Add([]byte(s), "github")
		f.Add([]byte(s), "../x")
	}
	for _, n := range []string{"", ".", "..", "a/b", "/abs", "-x", "A", "x.toml", strings.Repeat("a", 33), "a\x00b", "id_ed25519"} {
		f.Add([]byte("path = \"/a\"\nfingerprint = \"SHA256:x\"\n"), n)
	}
	f.Fuzz(func(t *testing.T, data []byte, name string) {
		parent := t.TempDir()
		r := Records{Dir: filepath.Join(parent, "keys")}
		if err := os.Mkdir(r.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.file("k"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		rec, err := r.Get("k")
		all, aerr := r.All()
		if aerr != nil {
			t.Fatal(aerr)
		}
		if err != nil {
			if len(all) != 0 {
				t.Fatalf("Get: %v, All: %v", err, all)
			}
		} else {
			if rec.Name != "k" || !filepath.IsAbs(rec.Path) || filepath.Clean(rec.Path) != rec.Path || !strings.HasPrefix(rec.Fingerprint, "SHA256:") {
				t.Fatalf("%q read as %+v", data, rec)
			}
			if len(all) != 1 || all[0] != rec {
				t.Fatalf("Get: %+v, All: %v", rec, all)
			}
			if err := r.Put(rec); err != nil {
				t.Fatalf("Put(%+v): %v", rec, err)
			}
			if back, err := r.Get("k"); err != nil || back != rec {
				t.Fatalf("%+v written reads as %+v, %v", rec, back, err)
			}
		}

		// Any name: only a checked one gets a file, and that in the dir.
		ok := settings.CheckSSHKeyName(name) == nil
		perr := r.Put(Record{Name: name, Path: "/k", Fingerprint: "SHA256:x"})
		_, gerr := r.Get(name)
		if ok != (perr == nil) || ok != (gerr == nil) {
			t.Fatalf("name %q, checked %v: Put %v, Get %v", name, ok, perr, gerr)
		}
		if derr := r.Drop(name); ok != (derr == nil) {
			t.Fatalf("name %q, checked %v: Drop %v", name, ok, derr)
		}
		if ents, err := os.ReadDir(parent); err != nil || len(ents) != 1 {
			t.Fatalf("name %q: beside the dir: %v, %v", name, ents, err)
		}
		ents, err := os.ReadDir(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if e.Name() != "k"+recordExt || !e.Type().IsRegular() {
				t.Fatalf("name %q: left %q in the dir", name, e.Name())
			}
		}
	})
}
