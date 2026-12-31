package main

// Fuzz targets of vmchamp auth's parsers: the machine side of auth
// claude and auth codex (the token the host sends, the login file that
// is there), what the login tools say (their answers, as the host reads
// them from the machine), the host's notes, and the names auth ssh reads
// from files; from the check before the release after v0.1.0-beta.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fuzzRefresh is the mark of the seeds' refresh tokens.
const fuzzRefresh = "RTMARKrefresh"

// fuzzCodexJWT is a token that expires in 2026-12.
func fuzzCodexJWT(sig string) string {
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1797000000}`)) + "." + sig
}

// fuzzHasRefresh tells whether the login file data, read apart, has a
// refresh token that is not empty in its login.
func fuzzHasRefresh(data []byte, codex bool) bool {
	var v map[string]json.RawMessage
	var login map[string]json.RawMessage
	key, in := "refreshToken", "claudeAiOauth"
	if codex {
		key, in = "refresh_token", "tokens"
	}
	// What is no object in an object has none.
	if json.Unmarshal(data, &v) != nil || json.Unmarshal(v[in], &login) != nil {
		return false
	}
	r := bytes.TrimSpace(login[key])
	return len(r) > 0 && string(r) != `""` && string(r) != "null"
}

// FuzzGuestAuthInstall: the machine side of auth claude and auth codex
// (vmchamp internal guest claudeauth|codexauth look, install, remove),
// whatever the login file there holds (existing; empty: none) and
// whatever the host sends as the token (fwd): each says one of its
// words or fails; a look reads back on the host (ParseHeld); an install
// or a remove that fails leaves the file as it was, a login of its own
// with the exit code claudeAuthOwnLogin; a file with a refresh token is
// never changed; after an install the file is valid JSON without a
// refresh token and look names a token of ours; after its remove look
// says none.
func FuzzGuestAuthInstall(f *testing.F) {
	claude := `{"accessToken":"sk-ant-oat01-x","expiresAt":1797000000000,"scopes":["user:inference"],"subscriptionType":"max"}`
	codex := `{"tokens":{"id_token":"a.b.c","access_token":"` + fuzzCodexJWT("sig") + `","account_id":"acct"},"last_refresh":"2026-12-14T10:11:12Z"}`
	codexOurs := `{"OPENAI_API_KEY":null,"auth_mode":"chatgptAuthTokens","last_refresh":"2026-12-14T10:11:12Z","tokens":{"access_token":"` + fuzzCodexJWT("old") + `","account_id":"acct","id_token":"a.b.c","refresh_token":""}}`
	for _, e := range []string{
		"", " \n", "{}", "null", "not json",
		`{"claudeAiOauth":` + claude + `,"mcpOAuth":{"a":1}}`,
		`{"claudeAiOauth":{"accessToken":"own","refreshToken":"` + fuzzRefresh + `","expiresAt":1,"scopes":["s"]}}`,
		`{"claudeAiOauth":{"accessToken":"old","refreshToken":"","expiresAt":0}}`,
		codexOurs,
		`{"auth_mode":"chatgpt","tokens":{"id_token":"a.b.c","access_token":"a.b.c","refresh_token":"` + fuzzRefresh + `","account_id":"x"},"last_refresh":"2026-12-14T10:11:12Z"}`,
		`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-x"}`,
	} {
		for _, fw := range []string{claude, codex, claude + claude, `{"refreshToken":"` + fuzzRefresh + `"}`, strings.Replace(codex, `"account_id"`, `"refresh_token":"`+fuzzRefresh+`","account_id"`, 1), "", "x"} {
			f.Add(false, []byte(e), []byte(fw))
			f.Add(true, []byte(e), []byte(fw))
		}
	}
	f.Fuzz(func(t *testing.T, isCodex bool, existing, fwd []byte) {
		path, guest, parseHeld := filepath.Join(t.TempDir(), claudeauth.CredFile), guestClaudeAuth, claudeauth.ParseHeld
		if isCodex {
			path, guest, parseHeld = filepath.Join(t.TempDir(), codexauth.AuthFile), guestCodexAuth, codexauth.ParseHeld
		}
		if len(existing) > 0 {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, existing, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		read := func() []byte {
			b, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return b
		}
		run := func(what string, in []byte, words ...string) (string, error) {
			var out bytes.Buffer
			err := guest(path, what, bytes.NewReader(in), &out)
			if err != nil {
				if e, ok := errors.AsType[*claudeExit](err); ok && e.code != claudeAuthOwnLogin {
					t.Fatalf("%s: exit code %d: %v", what, e.code, err)
				}
				if out.Len() != 0 {
					t.Fatalf("%s: %v, and said %q", what, err, out.String())
				}
				return "", err
			}
			if len(words) > 0 && !slices.Contains(words, out.String()) {
				t.Fatalf("%s said %q", what, out.String())
			}
			return out.String(), nil
		}
		look := func() (claudeauth.Held, error) {
			out, err := run("look", nil)
			if err != nil {
				return claudeauth.Held{}, err
			}
			h, perr := parseHeld(out)
			if perr != nil || h.Format()+"\n" != out {
				t.Fatalf("look said %q, the host reads %+v, %v", out, h, perr)
			}
			return h, nil
		}
		own := fuzzHasRefresh(existing, isCodex)
		if h, err := look(); err == nil && own && !h.Own {
			t.Fatalf("%q: look %+v", existing, h)
		}

		said, err := run("install", fwd, "installed\n", "unchanged\n")
		after := read()
		if (err != nil || said == "unchanged\n" || own) && !bytes.Equal(after, existing) {
			t.Fatalf("%q (a login of its own: %v): install %q, %v, now %q", existing, own, said, err, after)
		}
		if err == nil {
			if own || !json.Valid(after) || fuzzHasRefresh(after, isCodex) {
				t.Fatalf("%q (a login of its own: %v): installed %q", existing, own, after)
			}
			if h, err := look(); err != nil || h.Own || h.ID == "" {
				t.Fatalf("after install, look %+v, %v", h, err)
			}
		}
		said, rerr := run("remove", nil, "removed\n", "none\n")
		switch {
		case (rerr != nil || own) && !bytes.Equal(read(), after):
			t.Fatalf("%q (a login of its own: %v): remove %v, now %q", after, own, rerr, read())
		case err == nil && (rerr != nil || said != "removed\n"):
			t.Fatalf("after install, remove %q, %v", said, rerr)
		case own && rerr == nil:
			t.Fatalf("%q, a login of its own: remove %q", existing, said)
		}
		if rerr == nil {
			if h, err := look(); err != nil || h != (claudeauth.Held{}) {
				t.Fatalf("after remove (%q), look %+v, %v: %q", said, h, err, read())
			}
		}
	})
}

// fuzzFold are the values of the keys of m that are k in any case.
func fuzzFold(m map[string]any, k string) (vals []any) {
	for mk, v := range m {
		if strings.EqualFold(mk, k) {
			vals = append(vals, v)
		}
	}
	return vals
}

var fuzzCodexWhy = regexp.MustCompile(`^Codex named the HTTP status [45][0-9][0-9]$`)

// FuzzAuthSaid: whatever the login tools print: claudeAnswered takes
// only JSON whose result object (the last of a list) says it is no
// error, and takes that whatever text the result holds; codexEndedSaid
// takes a 401 status or one of Codex's words and nothing without them;
// the word the machine gives for an HTTP status is one the host reads
// (codexWhy), and the host says one of its own sentences whatever the
// machine gives; a version word is short printable ASCII.
func FuzzAuthSaid(f *testing.F) {
	for _, s := range []string{
		`{"type":"result","subtype":"success","is_error":false,"result":"OK"}`, `{"type":"result","is_error":true,"result":"OAuth token revoked"}`,
		`[{"type":"system"},{"type":"result","is_error":false}]`, `[{"type":"result","is_error":false},{"type":"assistant"}]`, `[]`, `null`,
		`{"type":"result"}`, `{"type":"result","is_error":null}`, `{"TYPE":"result","Is_Error":false}`, `{"type":"result","is_error":false}{"x":1}`,
		`{"type":"result","is_error":"false"}`, `[null]`, `[{"type":"result","is_error":false},5]`,
		"failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized", "Your refresh token has expired. Please sign in again.",
		"request id 1401x", "status 4011", "v1.401.2", "error 401.", "401", "http 503", "http 5033", "http 40", " http 429 \n", "500 Internal Server Error", "id-500-x 429",
		"timeout", "unclear", "none", "", "2.1.346", "codex-cli 0.174.0", "\x1b[31m1.0", strings.Repeat("9", 41),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if claudeAnswered(s) {
			var v any
			if json.Unmarshal([]byte(s), &v) != nil {
				t.Fatalf("%q is an answer and no JSON", s)
			}
			if l, ok := v.([]any); ok && len(l) > 0 {
				v = l[len(l)-1]
			}
			m, _ := v.(map[string]any)
			if !slices.Contains(fuzzFold(m, "type"), any("result")) || !slices.Contains(fuzzFold(m, "is_error"), any(false)) {
				t.Fatalf("%q is an answer", s)
			}
		}
		q, _ := json.Marshal(s)
		res := `{"type":"result","is_error":false,"result":` + string(q) + `}`
		bad := `{"type":"result","is_error":true,"result":` + string(q) + `}`
		if !claudeAnswered(res) || !claudeAnswered(" ["+bad+","+res+"]\n") || claudeAnswered(bad) || claudeAnswered("["+res+","+bad+"]") || claudeAnswered(res+"x") {
			t.Fatalf("a result with %q", s)
		}

		if codexEndedSaid(s) && !strings.Contains(s, "401") && !slices.ContainsFunc(codexEndedWords, func(w string) bool { return strings.Contains(s, w) }) {
			t.Fatalf("%q says the login ended", s)
		}
		if !codexEndedSaid(s+" failed: 401 Unauthorized") || !codexEndedSaid("HTTP 401 "+s) {
			t.Fatalf("a 401 with %q does not say the login ended", s)
		}
		if status := codexStatusRE.FindString(s); status != "" {
			if why := codexWhy("http " + status + "\n"); why != "Codex named the HTTP status "+status || !strings.Contains(s, status) {
				t.Fatalf("%q: the status %q, read by the host as %q", s, status, why)
			}
		}
		why := codexWhy(s)
		known := fuzzCodexWhy.MatchString(why) && strings.Contains(s, strings.TrimPrefix(why, "Codex named the HTTP status "))
		for _, w := range codexCheckWhy {
			known = known || why == w
		}
		if !known {
			t.Fatalf("the machine says %q, the host %q", s, why)
		}
		if versionWord(s) && (len(s) > 40 || strings.ContainsFunc(s, func(r rune) bool { return r < '!' || r > '~' })) {
			t.Fatalf("%q is a version word", s)
		}
	})
}

// FuzzAuthNotes: whatever is in a note file of the host (a machine's
// mark, the ended login, the failing renewal, its last try): it reads or
// it does not, never panics; one that reads is small valid JSON with
// what its reader asks for; a machine name is only ever a file in the
// marks' dir; what the status says of a mark is one of its phrases; and
// a note written over it reads back.
func FuzzAuthNotes(f *testing.F) {
	for _, s := range []string{
		`{"id":"0a1b2c3d","expires":1797000000000,"got":"2026-12-14T10:11:12Z"}`, `{"got":"2026-12-14T10:11:12Z","own":true}`,
		`{"found":"2026-12-14T10:11:12Z","id":"0a1b2c3d"}`, `{"found":"0001-01-01T00:00:00Z","id":"x"}`, `{"found":"2026-12-14T10:11:12Z","id":""}`,
		`{"since":"2026-12-14T10:11:12Z","last":"2026-12-14T11:11:12Z","what":"exit status 1\u001b[31m"}`, `{"last":"99999-01-01T00:00:00Z"}`,
		"2026-12-14T10:11:12.123456789Z\n", "2026-12-14T10:11:12+25:00", `{"got":"x"}`, `{"id":5}`, `{"expires":1e999}`, "null", "[]", "",
		`{"id":"0a1b2c3d","got":"2026-12-14T10:11:12Z"} x`, strings.Repeat(" ", 5000) + "{}",
	} {
		f.Add([]byte(s), "vmchamp-x")
	}
	for _, vm := range []string{"", ".", "..", "../x", "a/b", "/", "/abs", ".hidden", "a\x00b", "vmchamp-x\n"} {
		f.Add([]byte(`{"got":"2026-12-14T10:11:12Z","own":true}`), vm)
	}
	oldColor := ui.SetColor(false)
	f.Cleanup(func() { ui.SetColor(oldColor) })
	f.Fuzz(func(t *testing.T, data []byte, vm string) {
		dir := t.TempDir()
		oldClaude, oldAuth := claudeDir, authDir
		defer func() { claudeDir, authDir = oldClaude, oldAuth }()
		claudeDir = func() (string, error) { return filepath.Join(dir, "notes"), nil }
		authDir = func() (string, error) { return filepath.Join(dir, "run"), nil }
		for _, d := range []string{"notes", "run"} {
			if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		small := len(data) <= 4<<10 && json.Valid(data)
		put := func(path string, err error) {
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		cur := claudeauth.Stamp{ID: "0a1b2c3d", ExpiresAt: 1797000000000}
		for _, n := range []loginNotes{claudeNotes, codexNotes} {
			marks, _ := n.marksDir()
			path, err := n.markFile(vm)
			if err == nil {
				if filepath.Dir(path) != marks || filepath.Base(path) != vm {
					t.Fatalf("machine %q: mark file %q", vm, path)
				}
				if strings.ContainsRune(vm, 0) {
					continue // no file of that name
				}
				if err := os.MkdirAll(marks, 0o700); err != nil {
					t.Fatal(err)
				}
				put(path, nil)
			}
			m, ok := n.markLoad(vm)
			if ok && (err != nil || !small) {
				t.Fatalf("machine %q, %q: a mark %+v", vm, data, m)
			}
			for _, running := range []bool{false, true} {
				for _, c := range []claudeauth.Stamp{{}, cur} {
					text := n.markText(vm, running, c)
					if !slices.Contains([]string{"own login", "up to date", "at its next start", "none yet", "old token", "update pending"}, text) {
						t.Fatalf("mark text %q", text)
					}
					if ok && m.Own != (text == "own login") || text == "up to date" && (!ok || m.ID != c.ID || c.ID == "") {
						t.Fatalf("%q, login %+v: mark text %q", data, c, text)
					}
				}
			}

			put(n.endFile())
			e, ok := n.endLoad()
			if ok && (!small || e.Found.IsZero() || e.ID == "") {
				t.Fatalf("%q: an end %+v", data, e)
			}
			if ok {
				if err := n.endNote(e.ID, now); err != nil {
					t.Fatal(err)
				}
				if again, ok := n.endLoad(); !ok || again != e {
					t.Fatalf("%q: the same end noted again: %+v", data, again)
				}
			}
			if err := n.endNote("0a1b2c3d", now); err != nil {
				t.Fatal(err)
			}
			if e2, ok2 := n.endLoad(); !ok2 || e2.ID != "0a1b2c3d" || !(ok && e.ID == "0a1b2c3d") && !e2.Found.Equal(now) {
				t.Fatalf("%q: an end noted reads %+v, %v", data, e2, ok2)
			}
			if err := n.endClear(); err != nil {
				t.Fatal(err)
			}
			if _, ok := n.endLoad(); ok {
				t.Fatal("an end after endClear")
			}

			put(n.failFile())
			fl, ok := n.failLoad()
			if ok && (!small || fl.Last.IsZero()) {
				t.Fatalf("%q: a failure %+v", data, fl)
			}
			n.failNote(errors.New(string(data)), now)
			fl2, ok2 := n.failLoad()
			if !ok2 || !fl2.Last.Equal(now) || len(fl2.What) > 4*300 || !ok && !fl2.Since.Equal(now) {
				t.Fatalf("%q: a failure noted reads %+v, %v", data, fl2, ok2)
			}
			n.failClear()
			if _, ok := n.failLoad(); ok {
				t.Fatal("a failure after failClear")
			}

			put(n.triedFile())
			if at, ok := n.tried(); ok {
				if p, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data))); err != nil || !p.Equal(at) || len(data) > 64 {
					t.Fatalf("%q: tried at %v", data, at)
				}
			}
			n.triedNote(now)
			if at, ok := n.tried(); !ok || !at.Equal(now) {
				t.Fatalf("tried noted reads %v, %v", at, ok)
			}
		}
		ents, err := os.ReadDir(dir)
		if err != nil || len(ents) != 2 {
			t.Fatalf("machine %q: beside the notes: %v, %v", vm, ents, err)
		}
	})
}

// FuzzKnownHostIn: whatever a known_hosts file holds, the name the
// question shows for a host key is one plain printable word of a line
// with that key (no pattern, no hashed name, no brackets), and a first
// line with the key and a plain name is found.
func FuzzKnownHostIn(f *testing.F) {
	pub := func(seed byte) ssh.PublicKey {
		pk, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)).Public())
		if err != nil {
			f.Fatal(err)
		}
		return pk
	}
	key, other := pub(9), pub(8)
	line := func(hosts string, pk ssh.PublicKey) string {
		return hosts + " " + pk.Type() + " " + base64.StdEncoding.EncodeToString(pk.Marshal()) + "\n"
	}
	for _, s := range []string{
		line("github.com", key), line("github.com,140.82.121.4", key) + line("gitlab.com", other), line("gitlab.com", other) + line("[git.example.com]:2222", key),
		line("|1|c2FsdA==|aGFzaA==", key), line("*.example.com,!bad.example.com,good.example.com", key), "@cert-authority " + line("*.example.com", key),
		"@revoked " + line("evil.example.com", key), "# comment\n\n" + line("a.example", key),
		line("[::1]:22", key), line("[a]:1]:2", key), line("[[x]]", key), line("x", key)[:20], "github.com ssh-ed25519 AAAA\n", "", "\n",
		line("h", key) + "garbage line\n",
	} {
		f.Add([]byte(s))
	}
	b64 := []byte(base64.StdEncoding.EncodeToString(key.Marshal()))
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		name := knownHostIn(path, key.Marshal())
		if name != "" {
			if !bytes.Contains(data, b64[:len(b64)-4]) || !bytes.Contains(data, []byte(name)) {
				t.Fatalf("%q: %q, and the key is not there", data, name)
			}
			if strings.ContainsAny(name, "*?!,") || strings.HasPrefix(name, "|") || strings.HasPrefix(name, "[") {
				t.Fatalf("%q: the name %q", data, name)
			}
			if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) {
				t.Fatalf("%q: the name %q is not a printable word", data, name)
			}
		}
		if knownHostIn(path, other.Marshal()) != "" && !bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(other.Marshal())[:60])) {
			t.Fatalf("%q: a name for a key that is not there", data)
		}
		if err := os.WriteFile(path, append([]byte(line("first.example", key)), data...), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := knownHostIn(path, key.Marshal()); got != "first.example" {
			t.Fatalf("a first line with the key, then %q: %q", data, got)
		}
	})
}

// FuzzSSHKeyNames: the names and paths vmchamp auth ssh works out from
// what it is given: a key's name from a file name is none or a name
// CheckSSHKeyName takes; the project dir of a settings file's header is
// none or the absolute path of its first line; and under tells exactly
// whether a path is a dir or in it.
func FuzzSSHKeyNames(f *testing.F) {
	for _, s := range [][3]string{
		{"/home/me/.ssh/id_ed25519", "# vmchamp setup for /home/me/proj; change it with: vmchamp setup\nname = \"x\"\n", "home/me"},
		{"/home/me/.ssh/GitHub Key.pem", "# vmchamp setup for /a; change it with: vmchamp setup; change it with: vmchamp setup", "home"},
		{"-_-", "# vmchamp setup for relative; change it with: vmchamp setup\n", ""},
		{"/x/" + strings.Repeat("k", 40), "# vmchamp setup for /a\x1b[31m\r; change it with: vmchamp setup\r\n", "x/.."},
		{"", "", "."}, {"/", "\n# vmchamp setup for /a; change it with: vmchamp setup\n", "/"}, {"ä.pub", strings.Repeat("x", 9000), "..x"},
		{"a/..", "# vmchamp setup for /a; change it with: vmchamp setup", "a/../.."}, {"K\xffey", "\x00", "a//b/"},
	} {
		f.Add(s[0], []byte(s[1]), s[2])
	}
	f.Fuzz(func(t *testing.T, path string, file []byte, dir string) {
		if n := keyNameOf(path); n != "" && settings.CheckSSHKeyName(n) != nil {
			t.Fatalf("keyNameOf(%q) = %q: %v", path, n, settings.CheckSSHKeyName(n))
		}
		name := filepath.Join(t.TempDir(), "x.toml")
		if err := os.WriteFile(name, file, 0o600); err != nil {
			t.Fatal(err)
		}
		if d := headerDir(name); d != "" {
			first, _, _ := bytes.Cut(file, []byte("\n"))
			first = bytes.TrimSuffix(first, []byte("\r"))
			if !strings.HasPrefix(d, "/") || strings.Contains(d, "\n") || string(first) != "# vmchamp setup for "+d+"; change it with: vmchamp setup" {
				t.Fatalf("%q: header dir %q", file, d)
			}
		}
		p, d := filepath.Clean("/"+path), filepath.Clean("/"+dir)
		if want := p == d || d == "/" || strings.HasPrefix(p, d+"/"); under(p, d) != want {
			t.Fatalf("under(%q, %q) = %v", p, d, !want)
		}
		if under(p, "") {
			t.Fatalf("under(%q, no dir)", p)
		}
		if got := expandHome("~/"+path, "/home/me"); got != filepath.Join("/home/me", path) || expandHome(p, "/home/me") != p || expandHome("~", "/h") != "/h" {
			t.Fatalf("expandHome(~/%q) = %q", path, got)
		}
	})
}
