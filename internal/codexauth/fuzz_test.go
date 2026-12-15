package codexauth

// Fuzz targets of the two files this package reads as hostile: Codex's
// login file in the login machine's home (FromLogin, read on the host)
// and a machine's own login file (Install, Remove, Look, in the machine),
// and of the JWT claims; from the check before the release after
// v0.1.0-beta.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fuzzJWT is a token with the claims payload (JSON) and the mark in its
// signature part.
func fuzzJWT(payload, mark string) string {
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + mark
}

// The marks of the seeds' tokens: fuzzRT is in the refresh token only.
const (
	fuzzAT = "ATMARKaccess"
	fuzzRT = "RTMARKrefresh"
	fuzzIT = "ITMARKid"
)

// fuzzLoginFile is a login file as Codex writes it; refresh is its
// refresh token as JSON.
func fuzzLoginFile(mode, payload, refresh string) []byte {
	return fmt.Appendf(nil, `{
  "auth_mode": %s,
  "OPENAI_API_KEY": null,
  "tokens": {
    "id_token": %q,
    "access_token": %q,
    "refresh_token": %s,
    "account_id": "0a1b2c3d-acct"
  },
  "last_refresh": "2026-12-14T10:11:12.123456789Z"
}`, mode, fuzzJWT(`{"email":"me@example.com"}`, fuzzIT), fuzzJWT(payload, fuzzAT), refresh)
}

// fuzzWithoutRefresh is the login file data read apart, without its
// tokens' refresh token (rest, nil if it is no JSON object), and that
// refresh token if it is a string.
func fuzzWithoutRefresh(data []byte) (rest []byte, refresh string, v map[string]any) {
	if v = fuzzObject(data); v == nil {
		return nil, "", nil
	}
	if toks, ok := v[tokensKey].(map[string]any); ok {
		refresh, _ = toks[refreshKey].(string)
		delete(toks, refreshKey)
	}
	rest, _ = json.Marshal(v)
	return rest, refresh, v
}

// fuzzObject is the JSON object data read apart, its numbers as written
// (one beyond a float is a value too); nil for anything else.
func fuzzObject(data []byte) map[string]any {
	if !json.Valid(data) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v map[string]any
	if d.Decode(&v) != nil {
		return nil
	}
	return v
}

// fuzzMachineFile fails unless data is a machine's login file with t and
// nothing else: the mode of ours, a null API key, the empty refresh token.
func fuzzMachineFile(t *testing.T, data []byte, tok Token) {
	t.Helper()
	var m struct {
		Mode   *string           `json:"auth_mode"`
		APIKey json.RawMessage   `json:"OPENAI_API_KEY"`
		Tokens map[string]string `json:"tokens"`
		Last   *string           `json:"last_refresh"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil || d.More() {
		t.Fatalf("a machine's file %q: %v", data, err)
	}
	want := map[string]string{"id_token": tok.Tokens.IDToken, "access_token": tok.Tokens.AccessToken, "account_id": tok.Tokens.AccountID, refreshKey: ""}
	if m.Mode == nil || *m.Mode != ModeOurs || string(m.APIKey) != "null" || m.Last == nil || *m.Last != tok.LastRefresh || len(m.Tokens) != len(want) {
		t.Fatalf("a machine's file %q", data)
	}
	for k, v := range want {
		if got, ok := m.Tokens[k]; !ok || got != v {
			t.Fatalf("a machine's file %q: %s", data, k)
		}
	}
}

// FuzzFromLogin: whatever the login machine's login file holds, FromLogin
// (the host) reads a token or fails with words that quote nothing of it.
// A token it reads is a checked ChatGPT login's that had a refresh token;
// what leaves the host for a machine (Marshal) and the file the machine
// gets (machineFile) are valid JSON of exactly the known fields, read
// back the same, stay within the size bound, and never hold the refresh
// token (its mark, where the file has it in the refresh token only):
// the machine's file has the empty one.
func FuzzFromLogin(f *testing.F) {
	rt := `"` + fuzzRT + `"`
	const claims = `{"exp":1797000000,"iat":1796990000}`
	f.Add(fuzzLoginFile(`"chatgpt"`, claims, rt))
	f.Add(fuzzLoginFile("null", claims, rt))
	f.Add(fuzzLoginFile(`"chatgptAuthTokens"`, claims, `""`))
	f.Add(fuzzLoginFile(`"apikey"`, claims, rt))
	f.Add(fuzzLoginFile(`"chatgpt"`, claims, "null"))
	f.Add(fuzzLoginFile(`"chatgpt"`, claims, "12345"))
	f.Add(fuzzLoginFile(`"chatgpt"`, claims, `{"x":"`+fuzzRT+`"}`))
	f.Add(fuzzLoginFile(`"chatgpt"`, `{"exp":1e999}`, rt))
	f.Add(fuzzLoginFile(`"chatgpt"`, `{"exp":"soon"}`, rt))
	f.Add(fuzzLoginFile(`"chatgpt"`, `{"iat":1}`, rt))
	f.Add([]byte(`{"tokens":{"access_token":"a.b.c","refresh_token":"` + fuzzRT + `","refresh_token":""}}`))
	f.Add([]byte(`{"tokens":{"access_token":"` + fuzzJWT(claims, fuzzAT) + `","id_token":"a.b.c","account_id":"x","refresh_token":"` + fuzzRT + `","Refresh_Token":"other","REFRESH_TOKEN":1},"last_refresh":"2026-12-14T10:11:12Z","LAST_REFRESH":"` + fuzzRT + `"}`))
	f.Add([]byte(`{"OPENAI_API_KEY":"sk-x"}`))
	f.Add([]byte(`{"tokens":[]}`))
	f.Add([]byte(`{"tokens":{"id_token":{}}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(" \n"))
	f.Add([]byte(`{"tokens":{"refresh_token":"` + fuzzRT))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxFile {
			return // HostLogin reads no more
		}
		tok, err := FromLogin(slices.Clone(data))
		rest, refresh, v := fuzzWithoutRefresh(data)
		marked := rest != nil && bytes.Contains(data, []byte(fuzzRT)) && !bytes.Contains(rest, []byte(fuzzRT))
		if err != nil {
			msg := err.Error()
			if len(msg) > 200 || strings.Contains(msg, "MARK") || tok != (Token{}) {
				t.Fatalf("%q: error %q, token %v", data, msg, tok)
			}
			return
		}
		if err := tok.check(); err != nil {
			t.Fatalf("%q read, but: %v", data, err)
		}
		if mode, isStr := v[modeKey].(string); refresh == "" || isStr && mode != "" && mode != ModeLogin {
			t.Fatalf("%q read: a refresh token: %v, mode %v", data, refresh != "", v[modeKey])
		}
		if exp := tok.Expires(); exp.IsZero() || exp.Unix() > 1e12 || !tok.Valid(exp.Add(-time.Minute), 0) || tok.Valid(exp, 0) {
			t.Fatalf("%q read: expires %v", data, exp)
		}
		if s := tok.String(); strings.Contains(s, "MARK") || strings.Contains(s, ".") || s != tok.Stamp().String() {
			t.Fatalf("String %q", s)
		}

		fwd := tok.Marshal()
		if !json.Valid(fwd) || len(fwd) > MaxFile || marked && bytes.Contains(fwd, []byte(fuzzRT)) {
			t.Fatalf("%q forwarded as %q (%d bytes)", data, fwd, len(fwd))
		}
		var top map[string]json.RawMessage
		var toks map[string]string
		if json.Unmarshal(fwd, &top) != nil || len(top) != 2 || top[lastKey] == nil || json.Unmarshal(top[tokensKey], &toks) != nil || len(toks) != 3 {
			t.Fatalf("%q forwarded as %q", data, fwd)
		}
		if _, has := toks[refreshKey]; has {
			t.Fatalf("%q forwarded with a refresh token: %q", data, fwd)
		}
		back, err := ParseForward(fwd)
		if err != nil || !back.Same(tok) {
			t.Fatalf("%q forwarded as %q, read as %v, %v", data, fwd, back, err)
		}

		mf, err := machineFile(tok)
		if err != nil || !json.Valid(mf) {
			t.Fatalf("%q: a machine's file %q, %v", data, mf, err)
		}
		if marked && bytes.Contains(mf, []byte(fuzzRT)) {
			t.Fatalf("%q: the refresh token is in a machine's file %q", data, mf)
		}
		if len(mf) > 6*len(data)+512 {
			t.Fatalf("%d bytes read, a machine's file of %d", len(data), len(mf))
		}
		fuzzMachineFile(t, mf, tok)
	})
}

// fuzzKeeps tells whether a login file (not blank) is, read apart, one
// Install and Remove must leave alone: no JSON object, no tokens object,
// a refresh token that is not the empty string, another mode than ours,
// an API key.
func fuzzKeeps(existing []byte) bool {
	if len(existing) > MaxFile {
		return true
	}
	v := fuzzObject(existing)
	if v == nil {
		return true
	}
	toks, ok := v[tokensKey].(map[string]any)
	if !ok {
		return true
	}
	if r, ok := toks[refreshKey].(string); !ok || r != "" {
		return true
	}
	if m, ok := v[modeKey].(string); !ok || m != ModeOurs {
		return true
	}
	return v[apiKeyKey] != nil && v[apiKeyKey] != ""
}

// FuzzInstall: in a machine, whatever its login file holds (existing;
// there: whether there is one) and whatever comes as the token (fwd):
// ParseForward takes only a checked token of the known fields, its error
// quotes nothing; Install and Remove leave a file alone that is a login
// of its own (ErrOwnLogin, not a byte changed); a file Install writes is
// the machine's file of that token, valid JSON with the empty refresh
// token, mode 0600; Look names it by its Stamp and what it says reads
// back (ParseHeld); Remove removes only a file of ours.
func FuzzInstall(f *testing.F) {
	const claims = `{"exp":1797000000,"iat":1796990000}`
	tok := Token{Tokens: Tokens{IDToken: fuzzJWT("{}", fuzzIT), AccessToken: fuzzJWT(claims, fuzzAT), AccountID: "acct"}, LastRefresh: "2026-12-14T10:11:12Z"}
	other := tok
	other.Tokens.AccessToken = fuzzJWT(`{"exp":1798000000}`, "other")
	good := tok.Marshal()
	ours, _ := machineFile(tok)
	oursOld, _ := machineFile(other)
	rt := `"` + fuzzRT + `"`
	existing := [][]byte{
		nil, []byte(" \n"), ours, oursOld, fuzzLoginFile(`"chatgpt"`, claims, rt), fuzzLoginFile(`"chatgptAuthTokens"`, claims, rt),
		fuzzLoginFile(`"chatgptAuthTokens"`, claims, `""`), fuzzLoginFile(`"chatgptAuthTokens"`, claims, "null"),
		[]byte(`{"OPENAI_API_KEY":"sk-x","auth_mode":"apikey"}`), []byte(`{"auth_mode":"chatgptAuthTokens","OPENAI_API_KEY":"sk-x","tokens":{"refresh_token":""}}`),
		[]byte(`{"auth_mode":"chatgptAuthTokens","tokens":{"refresh_token":"","id_token":5}}`),
		[]byte(`{"auth_mode":"chatgptAuthTokens","tokens":{"refresh_token":"","refresh_token":"` + fuzzRT + `"}}`),
		[]byte("not json"), []byte("null"), []byte("{}"), []byte("[]"),
	}
	for _, e := range existing {
		f.Add(e, good, true)
	}
	f.Add([]byte(nil), good, false)
	for _, fw := range []string{
		`{"tokens":{"id_token":"a.b.c","access_token":"a.b.c","account_id":"x","refresh_token":"` + fuzzRT + `"},"last_refresh":"2026-12-14T10:11:12Z"}`,
		`{"tokens":{"id_token":"a.b.c","access_token":"a.b.c","account_id":"x"},"last_refresh":"2026-12-14T10:11:12Z","refresh_token":"x"}`,
		string(good) + string(good), string(good) + " x", `{}`, `null`, "", string(ours),
		`{"TOKENS":{"ID_TOKEN":"a.b.c","Access_Token":"` + fuzzJWT(claims, "x") + `","account_id":"x"},"last_refresh":"2026-12-14T10:11:12Z"}`,
	} {
		f.Add(ours, []byte(fw), true)
	}
	f.Fuzz(func(t *testing.T, existing, fwd []byte, there bool) {
		tok, err := ParseForward(slices.Clone(fwd))
		if err != nil {
			if msg := err.Error(); len(msg) > 200 || strings.Contains(msg, "MARK") {
				t.Fatalf("%q: error %q", fwd, msg)
			}
			return
		}
		if err := tok.check(); err != nil || len(fwd) > MaxFile {
			t.Fatalf("%q taken (%d bytes), but: %v", fwd, len(fwd), err)
		}
		if back, err := ParseForward(tok.Marshal()); err != nil || !back.Same(tok) {
			t.Fatalf("%q taken, written again it reads as %v, %v", fwd, back, err)
		}
		want, err := machineFile(tok)
		if err != nil {
			t.Fatal(err)
		}
		fuzzMachineFile(t, want, tok)

		path := filepath.Join(t.TempDir(), AuthFile)
		blank := len(bytes.TrimSpace(existing)) == 0
		if there {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, existing, 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			existing, blank = nil, true
		}
		keeps := !blank && fuzzKeeps(existing)
		read := func() []byte {
			b, err := os.ReadFile(path)
			if err != nil && (there || !errors.Is(err, os.ErrNotExist)) {
				t.Fatal(err)
			}
			return b
		}
		look := func() Held {
			h, err := Look(path)
			if err != nil {
				t.Fatalf("Look: %v", err)
			}
			back, err := ParseHeld(h.Format() + "\n")
			if err != nil || back != h {
				t.Fatalf("Look says %q, read as %+v, %v", h.Format(), back, err)
			}
			return h
		}
		before := look()
		if keeps && !before.Own || blank && before != (Held{}) {
			t.Fatalf("%q: Look %+v", existing, before)
		}

		changed, err := Install(path, tok)
		after := read()
		switch {
		case errors.Is(err, ErrOwnLogin):
			if blank || changed || !bytes.Equal(after, existing) || !look().Own {
				t.Fatalf("%q: %v, changed %v, now %q", existing, err, changed, after)
			}
			if removed, err := Remove(path); !errors.Is(err, ErrOwnLogin) || removed || !bytes.Equal(read(), existing) {
				t.Fatalf("%q: Remove %v, %v, now %q", existing, removed, err, read())
			}
			return
		case err != nil:
			t.Fatalf("%q: Install: %v", existing, err)
		case keeps:
			t.Fatalf("%q is a login of its own, Install wrote %q", existing, after)
		case !changed && (blank || !bytes.Equal(after, existing)):
			t.Fatalf("%q: unchanged, now %q", existing, after)
		case changed && !bytes.Equal(after, want):
			t.Fatalf("%q: installed %q, want %q", existing, after, want)
		}
		if changed {
			if fi, err := os.Lstat(path); err != nil || fi.Mode() != 0o600 {
				t.Fatalf("installed with %v, %v", fi.Mode(), err)
			}
		}
		// What is there now is ours with that token, written by Install
		// or as it was.
		var m struct {
			Mode   string            `json:"auth_mode"`
			Tokens map[string]string `json:"tokens"`
		}
		if err := json.Unmarshal(after, &m); err != nil || m.Mode != ModeOurs || m.Tokens[refreshKey] != "" || m.Tokens["access_token"] != tok.Tokens.AccessToken {
			t.Fatalf("%q: after Install %q: %v", existing, after, err)
		}
		if h := look(); h != (Held{Stamp: tok.Stamp()}) {
			t.Fatalf("after Install, Look %+v, want %v", h, tok.Stamp())
		}
		if again, err := Install(path, tok); err != nil || again {
			t.Fatalf("Install again: %v, %v", again, err)
		}
		if removed, err := Remove(path); err != nil || !removed {
			t.Fatalf("Remove: %v, %v", removed, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("after Remove: %v", err)
		}
		if removed, err := Remove(path); err != nil || removed || look() != (Held{}) {
			t.Fatalf("Remove again: %v, %v", removed, err)
		}
	})
}

// FuzzClaims: whatever a token is, its claims read as Unix seconds from
// 0 to 1e12 or as none (malformed base64 or JSON, huge or negative
// numbers), a claim that is read is the one the payload has, and
// Expires, Issued, Valid, Stamp and String hold for it without showing
// the token.
func FuzzClaims(f *testing.F) {
	for _, p := range []string{
		`{"exp":1797000000,"iat":1796990000}`, `{"exp":1e999}`, `{"exp":1e12}`, `{"exp":1000000000001}`, `{"exp":-1}`,
		`{"exp":1.9}`, `{"exp":9223372036854775807,"iat":9223372036854775808}`, `{"exp":1e308}`, `{"exp":null}`, `{"exp":"1797000000"}`,
		`{"exp":{"exp":1}}`, `[1797000000]`, `{"exp":1797000000`, `{"EXP":5,"Iat":6}`, `{"exp":1,"exp":2}`, `{"exp":0.5,"iat":1e-400}`, "nul", "",
		`{"exp":1797000000,"iat":-0}`, `{"exp":0x10}`, `{"exp":1797000000}{"exp":1}`,
	} {
		f.Add(fuzzJWT(p, "sig"))
	}
	for _, s := range []string{
		"", ".", "..", "a.b.c", "a.b.c.d", "a..c", "a.e30=.c", "a.e30.c", "a.e30==.c", "a.e+/0.c", "a.\x00.c", "a.eyJleHAiOjF9.c", "a.eyJleHAiOjF9\n.c",
		"a." + strings.Repeat("eyJl", 5000) + ".c", strings.Repeat(".", 100),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		exp, iat := claims(s)
		if exp < 0 || exp > 1e12 || iat < 0 || iat > 1e12 {
			t.Fatalf("%q: exp %d, iat %d", s, exp, iat)
		}
		if exp != 0 || iat != 0 {
			parts := strings.Split(s, ".")
			if len(parts) != 3 {
				t.Fatalf("%q: claims of %d parts", s, len(parts))
			}
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
			var c map[string]any
			if err != nil || json.Unmarshal(b, &c) != nil {
				t.Fatalf("%q: claims of %q, %v", s, b, err)
			}
			for k, got := range map[string]int64{"exp": exp, "iat": iat} {
				if got == 0 {
					continue
				}
				n := 0
				for ck, cv := range c {
					if fl, ok := cv.(float64); ok && strings.EqualFold(ck, k) && int64(fl) == got {
						n++
					}
				}
				if n == 0 {
					t.Fatalf("%q: %s %d is not in %q", s, k, got, b)
				}
			}
		}
		tok := Token{Tokens: Tokens{AccessToken: s}}
		if e := tok.Expires(); (exp == 0) != e.IsZero() || exp != 0 && e.Unix() != exp {
			t.Fatalf("%q: exp %d, Expires %v", s, exp, e)
		}
		if i := tok.Issued(); (iat == 0) != i.IsZero() || iat != 0 && i.Unix() != iat {
			t.Fatalf("%q: iat %d, Issued %v", s, iat, i)
		}
		if tok.Valid(time.Unix(exp, 0), 0) || exp > 0 && s != "" && !tok.Valid(time.Unix(exp-1, 0), 0) {
			t.Fatalf("%q: exp %d, Valid", s, exp)
		}
		st := tok.Stamp()
		if st.ExpiresAt != exp*1000 || len(st.ID) != 8 || st.ID != tok.ID() {
			t.Fatalf("%q: stamp %+v", s, st)
		}
		if str := tok.String(); str != st.String() || strings.Contains(s, ".") && strings.Contains(str, s) {
			t.Fatalf("%q: String %q", s, str)
		}
		if b, err := json.Marshal(st); err != nil || !json.Valid(b) {
			t.Fatalf("%q: stamp %v", s, err)
		}
		if jwtish(s) && (len(s) > maxJWT || strings.ContainsAny(s, " \t\r\n\x00\x1b\x7f")) {
			t.Fatalf("%q is a token", s)
		}
	})
}
