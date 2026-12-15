package codexauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Fake credentials only: no real token is ever in a test.
const fakeRefresh = "rt_FAKE-refresh-in-login-machine"

// jwt is a fake JWT with the claims exp and iat.
func jwt(what string, iat, exp time.Time) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "none"}) + "." + enc(map[string]any{"exp": exp.Unix(), "iat": iat.Unix(), "sub": "FAKE-" + what}) + ".FAKEsig"
}

var t0 = time.Unix(time.Now().Unix(), 0)

func tok() Token {
	return Token{Tokens: Tokens{IDToken: jwt("id", t0, t0.Add(time.Hour)), AccessToken: jwt("access", t0, t0.Add(240*time.Hour)), AccountID: "acct-FAKE"},
		LastRefresh: t0.UTC().Format(time.RFC3339Nano)}
}

// loginFile is the login machine's file as Codex 0.174.0 writes it, with
// mode, api key (nil: null) and refresh token (nil: the key is missing).
func loginFile(mode string, apiKey, refresh any) string {
	t := tok()
	toks := map[string]any{"id_token": t.Tokens.IDToken, "access_token": t.Tokens.AccessToken, "account_id": t.Tokens.AccountID,
		"login_owner_id": "owner-FAKE", "oauth_provenance": map[string]string{"issuer": "https://auth.openai.com", "client_id": "app_FAKE"}}
	if refresh != nil {
		toks["refresh_token"] = refresh
	}
	f := map[string]any{"OPENAI_API_KEY": apiKey, "tokens": toks, "last_refresh": t.LastRefresh}
	if mode != "" {
		f["auth_mode"] = mode
	}
	b, _ := json.Marshal(f)
	return string(b)
}

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

// The expiry and the issue time come from the access token's payload.
func TestTokenTimes(t *testing.T) {
	tk := tok()
	if !tk.Expires().Equal(t0.Add(240*time.Hour)) || !tk.Issued().Equal(t0) {
		t.Errorf("expires %v, issued %v", tk.Expires(), tk.Issued())
	}
	if !tk.Valid(t0, time.Hour) || tk.Valid(t0.Add(240*time.Hour), 0) {
		t.Error("Valid")
	}
	if st := tk.Stamp(); st.ExpiresAt != t0.Add(240*time.Hour).UnixMilli() || len(st.ID) != 8 {
		t.Errorf("stamp %+v", st)
	}
	for _, bad := range []string{"", "a.b", "a.!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("[1]")) + ".c", "a..c"} {
		if e := (Token{Tokens: Tokens{AccessToken: bad}}).Expires(); !e.IsZero() {
			t.Errorf("%q expires %v", bad, e)
		}
	}
}

// The token read from the login machine's file has no refresh token, in no
// form: not in the value, not in what is forwarded.
func TestFromLoginDropsRefresh(t *testing.T) {
	for _, mode := range []string{ModeLogin, ""} {
		got, err := FromLogin([]byte(loginFile(mode, nil, fakeRefresh)))
		if err != nil {
			t.Fatal(err)
		}
		if !got.Same(tok()) {
			t.Errorf("mode %q: got %+v", mode, got)
		}
		for what, s := range map[string]string{"Marshal": string(got.Marshal()), "the value": fmt.Sprintf("%+v %#v", got, got), "String": got.String()} {
			if strings.Contains(s, fakeRefresh) || strings.Contains(s, "refresh_token") || strings.Contains(s, "owner-FAKE") {
				t.Errorf("%s has what must stay behind: %s", what, s)
			}
		}
	}
	if s := tok().String(); strings.Contains(s, "FAKE") || strings.Contains(s, tok().Tokens.AccessToken) {
		t.Errorf("String shows the token: %s", s)
	}
}

// No login to hand on: no file content, no tokens, an API key, another
// mode, a login without a refresh token (a machine's copy of ours).
func TestFromLoginNoLogin(t *testing.T) {
	for what, c := range map[string]struct {
		data    string
		chatgpt bool
	}{
		"empty":            {"", false},
		"no tokens":        {`{"OPENAI_API_KEY":null,"tokens":null}`, false},
		"api key":          {`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-FAKE","tokens":null}`, true},
		"api key, no mode": {`{"OPENAI_API_KEY":"sk-FAKE"}`, true},
		"ours":             {loginFile(ModeOurs, nil, ""), true},
		"no refresh":       {loginFile(ModeLogin, nil, ""), true},
		"refresh null":     {loginFile(ModeLogin, nil, nil), true},
		"other mode":       {loginFile("personalAccessToken", nil, fakeRefresh), true},
	} {
		_, err := FromLogin([]byte(c.data))
		if !errors.Is(err, ErrNoLogin) || errors.Is(err, ErrNotChatGPT) != c.chatgpt {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, bad := range []string{"{", `[]`, `{"tokens":"x"}`, `{"tokens":{"access_token":5,"refresh_token":"` + fakeRefresh + `"}}`} {
		_, err := FromLogin([]byte(bad))
		if err == nil || errors.Is(err, ErrNoLogin) || strings.Contains(err.Error(), "FAKE") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// A token Codex could not use is refused, without quoting it.
	bad := strings.Replace(loginFile(ModeLogin, nil, fakeRefresh), tok().Tokens.AccessToken, "not-a-jwt-FAKE", 1)
	if _, err := FromLogin([]byte(bad)); err == nil || strings.Contains(err.Error(), "FAKE") {
		t.Errorf("no JWT: %v", err)
	}
}

// What the host forwards is a Token and nothing else: any other field is
// refused, at either level, so a refresh token can never pass, not even
// an empty one.
func TestParseForwardRefusesRefresh(t *testing.T) {
	good := tok().Marshal()
	if got, err := ParseForward(good); err != nil || !got.Same(tok()) {
		t.Fatalf("round trip: %v %+v", err, got)
	}
	var m map[string]any
	json.Unmarshal(good, &m)
	for what, change := range map[string]func(map[string]any){
		"refresh token in tokens": func(m map[string]any) { m["tokens"].(map[string]any)["refresh_token"] = fakeRefresh },
		"empty refresh token":     func(m map[string]any) { m["tokens"].(map[string]any)["refresh_token"] = "" },
		"refresh token on top":    func(m map[string]any) { m["refresh_token"] = fakeRefresh },
		"an api key":              func(m map[string]any) { m["OPENAI_API_KEY"] = "sk-FAKE" },
		"a mode":                  func(m map[string]any) { m["auth_mode"] = ModeLogin },
		"another field":           func(m map[string]any) { m["tokens"].(map[string]any)["login_owner_id"] = "x" },
	} {
		var c map[string]any
		json.Unmarshal(good, &c)
		change(c)
		b, _ := json.Marshal(c)
		if _, err := ParseForward(b); err == nil || strings.Contains(err.Error(), "FAKE") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := ParseForward(append(bytes.Clone(good), good...)); err == nil {
		t.Error("two tokens taken")
	}
	if _, err := ParseForward([]byte(loginFile(ModeLogin, nil, fakeRefresh))); err == nil {
		t.Error("the login machine's file taken as a token")
	}
	if _, err := ParseForward(bytes.Repeat([]byte(" "), MaxFile+1)); err == nil {
		t.Error("too long taken")
	}
	for what, change := range map[string]func(*Token){
		"no access token": func(t *Token) { t.Tokens.AccessToken = "" },
		"no id token":     func(t *Token) { t.Tokens.IDToken = "" },
		"no account":      func(t *Token) { t.Tokens.AccountID = "" },
		"no last refresh": func(t *Token) { t.LastRefresh = "" },
		"no expiry":       func(t *Token) { t.Tokens.AccessToken = "a.e30.c" },
		"a space":         func(t *Token) { t.Tokens.AccountID = "a b" },
	} {
		c := tok()
		change(&c)
		if _, err := ParseForward(c.Marshal()); err == nil {
			t.Errorf("%s: taken", what)
		}
	}
}

// The file a machine gets: mode chatgptAuthTokens, a null API key, the
// tokens with an empty refresh token, last_refresh; written whole, 0600,
// its dir 0700; nothing of the login machine's file that is not a Token's.
func TestInstallFileShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), AuthFile)
	login, err := FromLogin([]byte(loginFile(ModeLogin, nil, fakeRefresh)))
	if err != nil {
		t.Fatal(err)
	}
	changed, err := Install(path, login)
	if err != nil || !changed {
		t.Fatalf("install: %v %v", changed, err)
	}
	b, _ := os.ReadFile(path)
	var f map[string]json.RawMessage
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	var toks map[string]json.RawMessage
	json.Unmarshal(f["tokens"], &toks)
	tk := tok()
	want := map[string]string{"id_token": tk.Tokens.IDToken, "access_token": tk.Tokens.AccessToken, "account_id": tk.Tokens.AccountID, "refresh_token": ""}
	if len(toks) != len(want) {
		t.Errorf("tokens has %d keys: %s", len(toks), f["tokens"])
	}
	for k, v := range want {
		var s *string
		if json.Unmarshal(toks[k], &s) != nil || s == nil || *s != v {
			t.Errorf("tokens.%s = %s", k, toks[k])
		}
	}
	if string(f["auth_mode"]) != `"chatgptAuthTokens"` || string(f["OPENAI_API_KEY"]) != "null" || len(f) != 4 {
		t.Errorf("file: %s", b)
	}
	var last string
	if json.Unmarshal(f["last_refresh"], &last) != nil || last != tk.LastRefresh {
		t.Errorf("last_refresh %s", f["last_refresh"])
	}
	if bytes.Contains(b, []byte(fakeRefresh)) || bytes.Contains(b, []byte("owner-FAKE")) || bytes.Contains(b, []byte("oauth_provenance")) {
		t.Errorf("the file has what must stay behind: %s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
	if es, _ := os.ReadDir(filepath.Dir(path)); len(es) != 1 {
		t.Errorf("temp files left: %v", es)
	}
	// Again: unchanged. Another token: written. Look says which.
	if changed, err := Install(path, login); err != nil || changed {
		t.Errorf("again: %v %v", changed, err)
	}
	h, err := Look(path)
	if err != nil || h.Own || h.Stamp != tk.Stamp() || h.Format() != "token "+tk.ID()+" "+fmt.Sprint(tk.Stamp().ExpiresAt) {
		t.Errorf("look: %+v %v", h, err)
	}
	if back, err := ParseHeld(h.Format()); err != nil || back != h {
		t.Errorf("ParseHeld: %+v %v", back, err)
	}
	other := tok()
	other.Tokens.AccessToken = jwt("other", t0, t0.Add(time.Hour))
	if changed, err := Install(path, other); err != nil || !changed {
		t.Errorf("another: %v %v", changed, err)
	}
	// The login machine's file can never be installed as it is.
	if _, err := ParseForward([]byte(loginFile(ModeLogin, nil, fakeRefresh))); err == nil {
		t.Error("the login file taken")
	}
}

// owns are login files of a machine's own: never ours, whatever else they
// look like.
func owns() map[string]string {
	return map[string]string{
		"chatgpt login":            loginFile(ModeLogin, nil, "rt_own-FAKE"),
		"no mode":                  loginFile("", nil, "rt_own-FAKE"),
		"our mode, refresh token":  loginFile(ModeOurs, nil, "rt_own-FAKE"),
		"our mode, api key":        loginFile(ModeOurs, "sk-own-FAKE", ""),
		"our mode, no refresh key": loginFile(ModeOurs, nil, nil),
		"chatgpt, empty refresh":   loginFile(ModeLogin, nil, ""),
		"api key":                  `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-own-FAKE","tokens":null}`,
		"api key only":             `{"OPENAI_API_KEY":"sk-own-FAKE"}`,
		"other mode":               `{"auth_mode":"personalAccessToken","personal_access_token":"at-FAKE"}`,
		"no tokens":                `{"auth_mode":"chatgptAuthTokens","OPENAI_API_KEY":null,"tokens":null}`,
		"not JSON":                 "{ own FAKE",
		"a list":                   `["own"]`,
		"an empty object":          "{}",
	}
}

// A machine's own login is never overwritten and never removed, and Look
// tells nothing of it but that it is one.
func TestOwnLoginUntouched(t *testing.T) {
	for what, own := range owns() {
		path := filepath.Join(t.TempDir(), AuthFile)
		write(t, path, own, 0o600)
		if _, err := Install(path, tok()); !errors.Is(err, ErrOwnLogin) {
			t.Errorf("%s: install: %v", what, err)
		} else if strings.Contains(err.Error(), "FAKE") {
			t.Errorf("%s: install's error shows it: %v", what, err)
		}
		if removed, err := Remove(path); !errors.Is(err, ErrOwnLogin) || removed {
			t.Errorf("%s: remove: %v %v", what, removed, err)
		}
		if h, err := Look(path); err != nil || !h.Own || h.ID != "" || h.Format() != "own" {
			t.Errorf("%s: look: %+v %v", what, h, err)
		}
		if b, _ := os.ReadFile(path); string(b) != own {
			t.Errorf("%s: changed: %s", what, b)
		}
	}
}

// Remove deletes only the file Install wrote; none is none; a symlink or
// a dir is refused by all three, and the symlink's target stays.
func TestRemoveAndSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, AuthFile)
	if removed, err := Remove(path); err != nil || removed {
		t.Errorf("none: %v %v", removed, err)
	}
	if h, err := Look(path); err != nil || h.Format() != "none" {
		t.Errorf("none: %+v %v", h, err)
	}
	if _, err := Install(path, tok()); err != nil {
		t.Fatal(err)
	}
	if removed, err := Remove(path); err != nil || !removed {
		t.Errorf("ours: %v %v", removed, err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
	// An empty file is none, and is replaced.
	write(t, path, " \n", 0o600)
	if h, _ := Look(path); h.Format() != "none" {
		t.Errorf("empty: %+v", h)
	}
	if changed, err := Install(path, tok()); err != nil || !changed {
		t.Errorf("over an empty file: %v %v", changed, err)
	}
	os.Remove(path)

	target := filepath.Join(dir, "target")
	ours, _ := machineFile(tok())
	write(t, target, string(ours), 0o600)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(path, tok()); err == nil || errors.Is(err, ErrOwnLogin) {
		t.Errorf("install through a symlink: %v", err)
	}
	if _, err := Remove(path); err == nil {
		t.Error("remove through a symlink")
	}
	if _, err := Look(path); err == nil {
		t.Error("look through a symlink")
	}
	if b, _ := os.ReadFile(target); !bytes.Equal(b, ours) {
		t.Errorf("the symlink's target changed: %s", b)
	}
	os.Remove(path)
	os.Mkdir(path, 0o700)
	if _, err := Install(path, tok()); err == nil {
		t.Error("install over a dir")
	}
}

func hostHome(t *testing.T, data string) string {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, AuthFile), data, 0o600)
	return home
}

// HostLogin reads the login machine's login from its home: the token, when
// the file was written, never the refresh token; ErrNoLogin without one.
func TestHostLogin(t *testing.T) {
	home := hostHome(t, loginFile(ModeLogin, nil, fakeRefresh))
	l, err := HostLogin(home)
	if err != nil || !l.Token.Same(tok()) || time.Since(l.Written) > time.Minute {
		t.Fatalf("%+v %v", l, err)
	}
	if s := fmt.Sprintf("%+v %#v", l, l); strings.Contains(s, fakeRefresh) {
		t.Errorf("the login has the refresh token: %s", s)
	}
	if _, err := HostLogin(t.TempDir()); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no file: %v", err)
	}
	if _, err := HostLogin(hostHome(t, `{"OPENAI_API_KEY":"sk-FAKE"}`)); !errors.Is(err, ErrNoLogin) || !errors.Is(err, ErrNotChatGPT) || strings.Contains(err.Error(), "FAKE") {
		t.Errorf("an API key: %v", err)
	}
	if _, err := HostLogin(hostHome(t, "{"+fakeRefresh)); err == nil || strings.Contains(err.Error(), "FAKE") {
		t.Errorf("no JSON: %v", err)
	}
}

// The login machine writes its home: a symlink there, at the file or its
// dir, is never followed, and only a regular file is read.
func TestHostLoginHostile(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, loginFile(ModeLogin, nil, fakeRefresh), 0o600)

	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".codex"), 0o700)
	os.Symlink(secret, filepath.Join(home, AuthFile))
	if l, err := HostLogin(home); err == nil || errors.Is(err, ErrNoLogin) || l.Tokens.AccessToken != "" {
		t.Errorf("a symlink as the file: %+v %v", l, err)
	}

	home = t.TempDir()
	other := t.TempDir()
	write(t, filepath.Join(other, "auth.json"), loginFile(ModeLogin, nil, fakeRefresh), 0o600)
	os.Symlink(other, filepath.Join(home, ".codex"))
	if l, err := HostLogin(home); err == nil || errors.Is(err, ErrNoLogin) || l.Tokens.AccessToken != "" {
		t.Errorf("a symlink as its dir: %+v %v", l, err)
	}

	home = t.TempDir()
	os.MkdirAll(filepath.Join(home, AuthFile), 0o700)
	if _, err := HostLogin(home); err == nil || errors.Is(err, ErrNoLogin) {
		t.Errorf("a dir as the file: %v", err)
	}

	home = hostHome(t, strings.Repeat(" ", MaxFile+1))
	if _, err := HostLogin(home); err == nil || errors.Is(err, ErrNoLogin) {
		t.Errorf("too big: %v", err)
	}
}

// A ~/.codex that is a symlink (into a host directory, say) is not
// followed: nothing is read, written or removed behind it.
func TestSymlinkedDir(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(dir, "elsewhere")
	os.MkdirAll(elsewhere, 0o700)
	if err := os.Symlink(elsewhere, filepath.Join(dir, ".codex")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".codex", "auth.json")
	if _, err := Install(path, tok()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("install into a symlinked dir: %v", err)
	}
	if es, _ := os.ReadDir(elsewhere); len(es) != 0 {
		t.Errorf("written behind the symlink: %v", es)
	}
	ours, _ := machineFile(tok())
	write(t, filepath.Join(elsewhere, "auth.json"), string(ours), 0o600)
	if _, err := Look(path); err == nil {
		t.Error("look into a symlinked dir")
	}
	if _, err := Remove(path); err == nil {
		t.Error("remove in a symlinked dir")
	}
	if b, _ := os.ReadFile(filepath.Join(elsewhere, "auth.json")); !bytes.Equal(b, ours) {
		t.Errorf("the file behind the symlink changed: %s", b)
	}
}
