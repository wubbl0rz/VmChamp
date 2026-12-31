package claudeauth

// Fuzz targets of the two files this package reads as hostile: Claude
// Code's credentials file in the login machine's home (FromLogin,
// SignInEnds, read on the host) and a machine's own credentials file
// (Install, Remove, Look, in the machine), and of what a machine says
// its file holds (ParseHeld, read on the host); from the check before
// the release after v0.1.0-beta.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// The marks of the seeds' tokens: fuzzRT is in the refresh token only.
const (
	fuzzAT = "sk-ant-oat01-ATMARKaccess"
	fuzzRT = "sk-ant-ort01-RTMARKrefresh"
)

// fuzzCred is a credentials file as Claude Code writes it; refresh is
// its refresh token as JSON.
func fuzzCred(refresh string) []byte {
	return []byte(`{"claudeAiOauth":{"accessToken":"` + fuzzAT + `","refreshToken":` + refresh + `,"expiresAt":1797000000000,"refreshTokenExpiresAt":1799000000000,"scopes":["user:inference","user:profile"],"subscriptionType":"max","rateLimitTier":"default_claude_max_20x"},"mcpOAuth":{"srv|1":{"accessToken":"mcp-token","expiresAt":0}}}`)
}

// fuzzWithoutRefresh is the credentials file data read apart, without
// its login's refresh token (nil if it is no JSON object).
func fuzzWithoutRefresh(data []byte) (rest []byte, v map[string]any) {
	if json.Unmarshal(data, &v) != nil || v == nil {
		return nil, nil
	}
	if o, ok := v[oauthKey].(map[string]any); ok {
		delete(o, refreshKey)
	}
	rest, _ = json.Marshal(v)
	return rest, v
}

// fuzzKeyHas tells whether a key of the JSON value v, at any depth, has s.
func fuzzKeyHas(v any, s string) bool {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if strings.Contains(k, s) || fuzzKeyHas(e, s) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, func(e any) bool { return fuzzKeyHas(e, s) })
	}
	return false
}

// fuzzForwarded fails unless fwd is tok as a machine gets it: valid JSON
// of the token's fields and no other, read back the same.
func fuzzForwarded(t *testing.T, fwd []byte, tok Token) {
	t.Helper()
	var keys map[string]json.RawMessage
	if !json.Valid(fwd) || json.Unmarshal(fwd, &keys) != nil {
		t.Fatalf("forwarded %q", fwd)
	}
	for k := range keys {
		if !slices.Contains([]string{"accessToken", "expiresAt", "scopes", "subscriptionType", "subscriptionTypeSource", "rateLimitTier", "accountUuid", "organizationUuid"}, k) {
			t.Fatalf("forwarded with %q: %q", k, fwd)
		}
	}
	back, err := ParseForward(fwd)
	if err != nil || !back.Same(tok) || !reflect.DeepEqual(back, tok) {
		t.Fatalf("forwarded %q, read as %v, %v", fwd, back, err)
	}
}

// FuzzFromLogin: whatever the login machine's credentials file holds,
// FromLogin (the host) reads a token or fails with words that do not
// hold its tokens. A token it reads is a checked one; what leaves the
// host for a machine (Marshal) is valid JSON of exactly the token's
// fields, reads back the same, grows with the file only, and never holds
// the refresh token (its mark, where the file has it in the refresh
// token only). SignInEnds reads a time or fails.
func FuzzFromLogin(f *testing.F) {
	rt := `"` + fuzzRT + `"`
	f.Add(fuzzCred(rt))
	f.Add(fuzzCred(`""`))
	f.Add(fuzzCred("null"))
	f.Add(fuzzCred("12345"))
	f.Add(fuzzCred(`{"x":"` + fuzzRT + `"}`))
	f.Add(fuzzCred(rt + `,"refreshToken":""`))
	f.Add(fuzzCred(rt + `,"RefreshToken":"other","REFRESHTOKEN":1,"ACCESSTOKEN":"upper"`))
	f.Add([]byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"` + fuzzRT + `","expiresAt":0}}`))
	f.Add([]byte(`{"claudeAiOauth":{"accessToken":"a","refreshToken":"` + fuzzRT + `","expiresAt":1e999,"scopes":["s"]}}`))
	f.Add([]byte(`{"claudeAiOauth":{"accessToken":"a","expiresAt":9223372036854775807,"scopes":["s"],"refreshTokenExpiresAt":-1}}`))
	f.Add([]byte(`{"claudeAiOauth":{"accessToken":"a b","expiresAt":1,"scopes":[""]}}`))
	f.Add([]byte(`{"claudeAiOauth":{"accessToken":["` + fuzzAT + `"],"refreshToken":"` + fuzzRT + `"}}`))
	f.Add([]byte(`{"claudeAiOauth":{"` + fuzzRT + `": tru}}`))
	f.Add([]byte(`{"claudeAiOauth":null}`))
	f.Add([]byte(`{"claudeAiOauth":"x"}`))
	f.Add([]byte(`{"mcpOAuth":{}}`))
	f.Add([]byte(`null`))
	f.Add([]byte(""))
	f.Add([]byte(`{"claudeAiOauth":{"refreshToken":"` + fuzzRT))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxFile {
			return // HostLogin reads no more
		}
		tok, err := FromLogin(slices.Clone(data))
		rest, v := fuzzWithoutRefresh(data)
		marked := rest != nil && bytes.Contains(data, []byte("RTMARK")) && !bytes.Contains(rest, []byte("RTMARK"))
		ends, eerr := SignInEnds(slices.Clone(data))
		if eerr == nil && ends.UnixMilli() <= 0 {
			t.Fatalf("%q: the sign-in ends %v, the login: %v", data, ends, err)
		}
		if err != nil {
			msg := err.Error()
			if len(msg) > 400 || tok.AccessToken != "" {
				t.Fatalf("%q: error %q, token %v", data, msg, tok)
			}
			// Its tokens are values: the words of an error name no value.
			if v != nil && !fuzzKeyHas(v, "MARK") && strings.Contains(msg, "MARK") {
				t.Fatalf("%q: the error holds a token: %q", data, msg)
			}
			return
		}
		if err := tok.check(); err != nil {
			t.Fatalf("%q read, but: %v", data, err)
		}
		if tok.ExpiresAt <= 0 || !tok.Valid(tok.Expires().Add(-time.Millisecond), 0) || tok.Valid(tok.Expires(), 0) {
			t.Fatalf("%q read: expires %d", data, tok.ExpiresAt)
		}
		if s := tok.String(); strings.Contains(s, tok.AccessToken) && len(tok.AccessToken) > 8 || s != tok.Stamp().String() || !stampID(tok.ID()) {
			t.Fatalf("String %q", s)
		}
		fwd := tok.Marshal()
		fuzzForwarded(t, fwd, tok)
		if marked && bytes.Contains(fwd, []byte("RTMARK")) {
			t.Fatalf("%q: the refresh token is forwarded: %q", data, fwd)
		}
		if len(fwd) > 6*len(data)+256 {
			t.Fatalf("%d bytes read, %d forwarded", len(data), len(fwd))
		}
	})
}

// fuzzValue is the JSON value data read apart, its numbers as written
// (one beyond a float is a value too).
func fuzzValue(data []byte) (v any, ok bool) {
	if !json.Valid(data) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return v, d.Decode(&v) == nil
}

// fuzzKeys are the keys of a credentials file read apart, without its
// login; nil for what is no JSON object.
func fuzzKeys(data []byte) map[string]any {
	v, _ := fuzzValue(data)
	m, _ := v.(map[string]any)
	if m != nil {
		delete(m, oauthKey)
	}
	return m
}

// fuzzKeeps tells whether a credentials file (not blank) is, read apart,
// one Install and Remove must leave alone: no JSON, too big, or its login
// has a refresh token (or is nothing we can judge).
func fuzzKeeps(existing []byte) bool {
	if len(existing) > MaxFile {
		return true
	}
	v, ok := fuzzValue(existing)
	if !ok {
		return true
	}
	if v == nil {
		return false
	}
	top, ok := v.(map[string]any)
	if !ok {
		return true
	}
	o, has := top[oauthKey]
	if !has || o == nil {
		return false
	}
	m, ok := o.(map[string]any)
	if !ok {
		return true
	}
	r, has := m[refreshKey]
	return has && r != nil && r != ""
}

// FuzzInstall: in a machine, whatever its credentials file holds
// (existing; there: whether there is one) and whatever comes as the
// token (fwd): ParseForward takes only a checked token of the known
// fields; Install and Remove leave a file alone that is no credentials
// file or holds a login of its own (not a byte changed); a file Install
// writes is valid JSON, mode 0600, with the token as its login, no
// refresh token, and every other key as it was; Look names it by its
// Stamp and what it says reads back (ParseHeld); Remove takes out only
// that login.
func FuzzInstall(f *testing.F) {
	tok := Token{AccessToken: fuzzAT, ExpiresAt: 1797000000000, Scopes: []string{"user:inference", "user:profile"}, SubscriptionType: "max", RateLimitTier: "default_claude_max_20x"}
	good := tok.Marshal()
	old := tok
	old.AccessToken = "sk-ant-oat01-old"
	rt := `"` + fuzzRT + `"`
	for _, e := range [][]byte{
		nil, []byte(" \n"), []byte(`{"claudeAiOauth":` + string(good) + `}`), []byte(`{"claudeAiOauth":` + string(old.Marshal()) + `,"mcpOAuth":{"a":[1,2.50,"x"]},"n":123456789012345678901234567890}`),
		fuzzCred(rt), fuzzCred(`""`), fuzzCred("null"), fuzzCred("0"), fuzzCred("[]"), fuzzCred(`"",` + `"refreshToken":` + rt),
		[]byte(`{"claudeAiOauth":null,"k":"v"}`), []byte(`{"claudeAiOauth":"x"}`), []byte(`{"claudeAiOauth":[]}`), []byte(`{"claudeAiOauth":{"RefreshToken":"x"}}`),
		[]byte(`{"mcpOAuth":{"refreshToken":"` + fuzzRT + `"}}`), []byte("{\"a\":\"\xff\",\"b\":\"\\ud800\"}"), []byte(`{"a":1e400}`),
		[]byte("not json"), []byte("null"), []byte("{}"), []byte("[]"), []byte(`{"a":1}{"b":2}`),
	} {
		f.Add(e, good, true)
	}
	f.Add([]byte(`{"claudeAiOauth":`+strings.TrimSuffix(string(good), "}")+`,"refreshTokenX":`+rt+`}}`), good, true)
	f.Add([]byte(nil), good, false)
	for _, fw := range []string{
		`{"accessToken":"a","expiresAt":1,"scopes":["s"],"refreshToken":"` + fuzzRT + `"}`, `{"accessToken":"a","expiresAt":1,"scopes":["s"]}`, `{"ACCESSTOKEN":"a","ExpiresAt":1,"scopes":["s"]}`,
		`{"accessToken":"a","expiresAt":1,"scopes":[]}`, `{"accessToken":"a","expiresAt":-1,"scopes":["s"]}`, `{"accessToken":"a\n","expiresAt":1,"scopes":["s"]}`,
		string(good) + string(good), string(good) + " x", "{}", "null", "", string(fuzzCred(rt)),
	} {
		f.Add(fuzzCred(`""`), []byte(fw), true)
	}
	f.Fuzz(func(t *testing.T, existing, fwd []byte, there bool) {
		tok, err := ParseForward(slices.Clone(fwd))
		if err != nil {
			var v any
			if msg := err.Error(); len(msg) > 400 || json.Unmarshal(fwd, &v) == nil && !fuzzKeyHas(v, "MARK") && strings.Contains(msg, "MARK") {
				t.Fatalf("%q: error %q", fwd, msg)
			}
			return
		}
		if err := tok.check(); err != nil || len(fwd) > MaxFile {
			t.Fatalf("%q taken (%d bytes), but: %v", fwd, len(fwd), err)
		}
		want := tok.Marshal()
		fuzzForwarded(t, want, tok)

		path := filepath.Join(t.TempDir(), CredFile)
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
		was := fuzzKeys(existing)
		read := func() []byte {
			b, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return b
		}
		look := func() (Held, error) {
			h, err := Look(path)
			if err != nil {
				return h, err
			}
			back, err := ParseHeld(h.Format() + "\n")
			if err != nil || back != h {
				t.Fatalf("Look says %q, read as %+v, %v", h.Format(), back, err)
			}
			return h, nil
		}
		if h, err := look(); err == nil && (blank && h != (Held{}) || keeps && !h.Own) {
			t.Fatalf("%q: Look %+v", existing, h)
		}

		changed, err := Install(path, tok)
		after := read()
		if err != nil {
			if !keeps || changed || !bytes.Equal(after, existing) {
				t.Fatalf("%q (a login of its own: %v): Install: %v, changed %v, now %q", existing, keeps, err, changed, after)
			}
			if removed, err := Remove(path); err == nil || removed || !bytes.Equal(read(), existing) {
				t.Fatalf("%q: Remove %v, %v, now %q", existing, removed, err, read())
			}
			return
		}
		switch {
		case keeps:
			t.Fatalf("%q is a login of its own, Install wrote %q", existing, after)
		case !changed && (blank || !bytes.Equal(after, existing)):
			t.Fatalf("%q: unchanged, now %q", existing, after)
		}
		if changed {
			if fi, err := os.Lstat(path); err != nil || fi.Mode() != 0o600 {
				t.Fatalf("installed with %v, %v", fi.Mode(), err)
			}
		}
		// What is there now: the token as the login, without a refresh
		// token, and the other keys as they were.
		var raw map[string]json.RawMessage
		if !json.Valid(after) || json.Unmarshal(after, &raw) != nil || hasRefresh(raw) {
			t.Fatalf("%q: after Install %q", existing, after)
		}
		if changed {
			// Written by Install: the token's fields and no other.
			if got, err := ParseForward(raw[oauthKey]); err != nil || !got.Same(tok) {
				t.Fatalf("%q: after Install the login is %q: %v", existing, raw[oauthKey], err)
			}
		}
		var got Token
		if err := json.Unmarshal(raw[oauthKey], &got); err != nil || !got.Same(tok) {
			t.Fatalf("%q: after Install the login is %q: %v", existing, raw[oauthKey], err)
		}
		now := fuzzKeys(after)
		if len(now) != len(was) || len(was) > 0 && !reflect.DeepEqual(now, was) {
			t.Fatalf("%q: after Install the other keys are %v, were %v", existing, now, was)
		}
		// An unchanged file may hold one under a key that nobody reads.
		if rest, _ := json.Marshal(was); changed && bytes.Contains(after, []byte("RTMARK")) && !bytes.Contains(rest, []byte("RTMARK")) && !bytes.Contains(want, []byte("RTMARK")) {
			t.Fatalf("%q: after Install a refresh token: %q", existing, after)
		}
		if h, err := look(); err != nil || h != (Held{Stamp: tok.Stamp()}) {
			t.Fatalf("after Install, Look %+v, %v, want %v", h, err, tok.Stamp())
		}
		if again, err := Install(path, tok); err != nil || again {
			t.Fatalf("Install again: %v, %v", again, err)
		}
		if removed, err := Remove(path); err != nil || !removed {
			t.Fatalf("Remove: %v, %v", removed, err)
		}
		left := read()
		if len(was) == 0 {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("after Remove: %v, %q", err, left)
			}
		} else {
			if l, _ := fuzzValue(left); !reflect.DeepEqual(l, any(was)) {
				t.Fatalf("%q: after Remove %q", existing, left)
			}
		}
		if removed, err := Remove(path); err != nil || removed {
			t.Fatalf("Remove again: %v, %v", removed, err)
		}
	})
}

// FuzzParseHeld: whatever a machine says its file holds, ParseHeld reads
// one of the four shapes or fails with a short printable error; what it
// reads has a fingerprint of 8 hex digits (or none) and an expiry of at
// most 16 digits, and reads back the same from Format.
func FuzzParseHeld(f *testing.F) {
	for _, s := range []string{
		"none\n", "own\n", "token 0a1b2c3d 1797000000000\n", "own 0a1b2c3d 1797000000000\n", "none", "token 0a1b2c3d 0", "token 0A1B2C3D 1",
		"token 0a1b2c3d -1", "token 0a1b2c3d 99999999999999999", "token 0a1b2c3d 9999999999999999", "token 0a1b2c3d 1 x", "token  0a1b2c3d 1",
		"token 0a1b2c3d 0001", "none\n\n", "own\r\n", "\x1b[31mnone", "token \x1b[2J\x00\x07 1", "token 0a1b2c3d \u0661", "", " ", "TOKEN 0a1b2c3d 1",
		"token " + strings.Repeat("\xff", 100) + " 1", strings.Repeat("x ", 1000),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		h, err := ParseHeld(s)
		if err != nil {
			msg := err.Error()
			if len(msg) > 400 || !utf8.ValidString(msg) || strings.ContainsFunc(msg, func(r rune) bool { return !unicode.IsPrint(r) }) {
				t.Fatalf("%q: error %q", s, msg)
			}
			return
		}
		if h.ID != "" && !stampID(h.ID) || h.ID == "" && h.ExpiresAt != 0 || h.ExpiresAt < 0 || h.ExpiresAt > 9999999999999999 {
			t.Fatalf("%q read as %+v", s, h)
		}
		back, err := ParseHeld(h.Format())
		if err != nil || back != h {
			t.Fatalf("%q read as %+v, written %q, read as %+v, %v", s, h, h.Format(), back, err)
		}
		if w := strings.Fields(strings.TrimSuffix(s, "\n")); len(w) == 0 || w[0] != strings.Fields(h.Format())[0] {
			t.Fatalf("%q read as %q", s, h.Format())
		}
		_ = h.Stamp.String()
		if h.Valid(h.Expires(), 0) || h.ID == "" && h.Valid(time.Time{}, 0) {
			t.Fatalf("%q: valid at its expiry, or without a token", s)
		}
	})
}
