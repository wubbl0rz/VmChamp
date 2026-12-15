package claudeauth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// Fake credentials only: no real token is ever in a test.
const (
	fakeAccess  = "sk-ant-oat01-FAKE-access-0001"
	fakeRefresh = "sk-ant-ort01-FAKE-refresh-0001"
)

func loginFile(refresh any) string {
	o := map[string]any{"accessToken": fakeAccess, "expiresAt": int64(1_900_000_000_000), "scopes": []string{"user:inference", "user:profile"}, "subscriptionType": "max", "rateLimitTier": "default_claude_max_20x", "accountUuid": "00000000-fake-acct"}
	if refresh != nil {
		o["refreshToken"], o["refreshTokenExpiresAt"] = refresh, int64(1_950_000_000_000)
	}
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": o, "mcpOAuth": map[string]any{"srv": map[string]any{"accessToken": "mcp-FAKE"}}})
	return string(b)
}

func tok() Token {
	return Token{AccessToken: fakeAccess, ExpiresAt: 1_900_000_000_000, Scopes: []string{"user:inference", "user:profile"}, SubscriptionType: "max", RateLimitTier: "default_claude_max_20x", AccountUUID: "00000000-fake-acct"}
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

// The login machine's file has a refresh token: what leaves it has none.
func TestFromLoginDropsRefresh(t *testing.T) {
	got, err := FromLogin([]byte(loginFile(fakeRefresh)))
	if err != nil {
		t.Fatal(err)
	}
	out := string(got.Marshal())
	if strings.Contains(out, fakeRefresh) || strings.Contains(out, refreshKey) || strings.Contains(out, "mcp-FAKE") {
		t.Fatalf("forwarded %s", out)
	}
	if !got.Same(tok()) {
		t.Fatalf("got %s", got)
	}
	// As Claude Code leaves it after a sign-in ended at Anthropic.
	if _, err := FromLogin([]byte(`{"claudeAiOauth":{"accessToken":"","expiresAt":1,"scopes":["a"]}}`)); !errors.Is(err, ErrNoLogin) {
		t.Errorf("emptied login: %v, want ErrNoLogin", err)
	}
	if _, err := FromLogin([]byte(`{"mcpOAuth":{}}`)); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no login: %v", err)
	}
	if _, err := FromLogin([]byte(`{"claudeAiOauth":{"accessToken":"x","expiresAt":1}}`)); err == nil {
		t.Error("no scopes taken")
	}
}

// What the host forwards may never carry a refresh token, nor anything
// else but the three fields.
func TestParseForwardRefusesRefresh(t *testing.T) {
	if _, err := ParseForward(tok().Marshal()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"accessToken":"` + fakeAccess + `","expiresAt":1900000000000,"scopes":["a"],"refreshToken":"` + fakeRefresh + `"}`,
		`{"accessToken":"` + fakeAccess + `","expiresAt":1900000000000,"scopes":["a"],"x":1}`,
		`{"accessToken":"a b","expiresAt":1900000000000,"scopes":["a"]}`,
		`{"accessToken":"` + fakeAccess + `","expiresAt":0,"scopes":["a"]}`,
		string(tok().Marshal()) + `{}`,
	} {
		if _, err := ParseForward([]byte(bad)); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}

// A machine's own login (a file with a refresh token) is never overwritten
// nor removed.
func TestInstallKeepsOwnLogin(t *testing.T) {
	for _, refresh := range []any{fakeRefresh, map[string]any{"x": 1}} {
		path := filepath.Join(t.TempDir(), CredFile)
		own := loginFile(refresh)
		write(t, path, own, 0o600)
		other := tok()
		other.AccessToken = "sk-ant-oat01-FAKE-other"
		if _, err := Install(path, other); !errors.Is(err, ErrOwnLogin) {
			t.Errorf("install over %v: %v", refresh, err)
		}
		if _, err := Remove(path); !errors.Is(err, ErrOwnLogin) {
			t.Errorf("remove of %v: %v", refresh, err)
		}
		if b, _ := os.ReadFile(path); string(b) != own {
			t.Errorf("own login changed: %s", b)
		}
	}
	// Absent, null and "" are no refresh token (the spike's E1).
	for _, refresh := range []string{``, `"refreshToken":null,`, `"refreshToken":"",`} {
		path := filepath.Join(t.TempDir(), CredFile)
		write(t, path, `{"claudeAiOauth":{`+refresh+`"accessToken":"old","expiresAt":1,"scopes":["a"]}}`, 0o600)
		if changed, err := Install(path, tok()); err != nil || !changed {
			t.Errorf("%q: %v %v", refresh, changed, err)
		}
	}
}

// Install writes a new file of mode 0600 (also over a 0644 one), keeps the
// other keys, and refuses a symlink.
func TestInstallAtomic0600(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, CredFile)
	write(t, path, `{"mcpOAuth":{"srv":{"accessToken":"mcp-FAKE"}}}`, 0o644)
	before, _ := os.Stat(path)
	changed, err := Install(path, tok())
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if os.SameFile(before, fi) {
		t.Error("written in place, not renamed over")
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "mcp-FAKE") || !strings.Contains(string(b), fakeAccess) {
		t.Errorf("file %s", b)
	}
	if changed, err := Install(path, tok()); err != nil || changed {
		t.Errorf("same token again: %v %v", changed, err)
	}
	ents, _ := os.ReadDir(filepath.Dir(path))
	if len(ents) != 1 {
		t.Errorf("left %v", ents)
	}
	// New dir: 0700.
	path2 := filepath.Join(t.TempDir(), CredFile)
	if _, err := Install(path2, tok()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Dir(path2)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
	// A symlink to elsewhere is not followed.
	target := filepath.Join(t.TempDir(), "elsewhere")
	write(t, target, "{}", 0o644)
	link := filepath.Join(t.TempDir(), CredFile)
	os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(link, tok()); err == nil {
		t.Error("symlink followed")
	}
	if b, _ := os.ReadFile(target); string(b) != "{}" {
		t.Errorf("target written: %s", b)
	}
}

func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), CredFile)
	write(t, path, `{"mcpOAuth":{}}`, 0o600)
	Install(path, tok())
	if removed, err := Remove(path); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"mcpOAuth":{}}` {
		t.Errorf("left %s", b)
	}
	if removed, err := Remove(path); err != nil || removed {
		t.Error(removed, err)
	}
	os.Remove(path)
	Install(path, tok())
	if removed, err := Remove(path); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file stays: %v", err)
	}
}

// Look says what a credentials file holds without a secret: none, a token
// of ours (fingerprint and expiry), a login of its own; a token Claude
// Code wrote over (expiresAt 0) is a token that is not valid. What it
// says passes Format and ParseHeld, and never shows a token.
func TestLook(t *testing.T) {
	path := filepath.Join(t.TempDir(), CredFile)
	now := time.UnixMilli(1_800_000_000_000)
	look := func() Held {
		t.Helper()
		h, err := Look(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(h.Format(), "FAKE") {
			t.Fatalf("%q shows a token", h.Format())
		}
		back, err := ParseHeld(h.Format() + "\n")
		if err != nil || back != h {
			t.Fatalf("%q read back as %+v: %v", h.Format(), back, err)
		}
		return h
	}
	if h := look(); h != (Held{}) || h.Format() != "none" || h.Valid(now, 0) {
		t.Errorf("no file: %+v", h)
	}
	write(t, path, `{"mcpOAuth":{}}`, 0o600)
	if h := look(); h != (Held{}) {
		t.Errorf("no login: %+v", h)
	}
	if _, err := Install(path, tok()); err != nil {
		t.Fatal(err)
	}
	if h := look(); h.Own || h.Stamp != tok().Stamp() || !h.Valid(now, time.Hour) || h.Valid(tok().Expires(), 0) {
		t.Errorf("ours: %+v", h)
	}
	gutted := tok()
	gutted.ExpiresAt = 0
	write(t, path, `{"claudeAiOauth":`+string(gutted.Marshal())+`}`, 0o600)
	if h := look(); h.Own || h.ID != tok().ID() || h.Valid(now, 0) {
		t.Errorf("written over: %+v", h)
	}
	write(t, path, loginFile(fakeRefresh), 0o600)
	if h := look(); !h.Own || h.Stamp != tok().Stamp() {
		t.Errorf("own: %+v", h)
	}
	write(t, path, `{"claudeAiOauth":"what"}`, 0o600)
	if h := look(); !h.Own {
		t.Errorf("not ours to judge: %+v", h)
	}
	write(t, path, "{", 0o600)
	if _, err := Look(path); err == nil {
		t.Error("a cut file taken")
	}
	os.Remove(path)
	if err := os.Symlink("/etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	if _, err := Look(path); err == nil {
		t.Error("a symlink followed")
	}
}

// What a machine says to the host is a fingerprint and an expiry, nothing
// else gets through: no token, no other words.
func TestParseHeld(t *testing.T) {
	for _, s := range []string{"", "token", "token " + fakeAccess + " 1", "token 0123abcd", "own 0123abcd x", "none 0123abcd 1", "none more", "token 0123abcd 1\nmore"} {
		if _, err := ParseHeld(s); err == nil {
			t.Errorf("ParseHeld took %q", s)
		}
	}
}

// Logs and output name a token by ID and expiry only.
func TestStringHidesToken(t *testing.T) {
	s := tok().String() + tok().ID()
	if strings.Contains(s, "FAKE") || strings.Contains(s, "sk-ant") {
		t.Errorf("%s", s)
	}
	if !tok().Valid(time.UnixMilli(1_900_000_000_000).Add(-time.Hour), time.Minute) || tok().Valid(time.UnixMilli(1_900_000_000_000), 0) {
		t.Error("Valid")
	}
}

// The sign-in end comes out of the login machine's file alone.
func TestSignInEnds(t *testing.T) {
	got, err := SignInEnds([]byte(loginFile(fakeRefresh)))
	if err != nil || got.UnixMilli() != 1_950_000_000_000 {
		t.Fatal(got, err)
	}
	if _, err := SignInEnds([]byte(loginFile(nil))); !errors.Is(err, ErrNoEnds) {
		t.Errorf("no end: %v", err)
	}
	if _, err := SignInEnds([]byte(`{"mcpOAuth":{}}`)); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no login: %v", err)
	}
}

// hostHome is a login machine home with the credentials file data.
func hostHome(t *testing.T, data string) string {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, CredFile), data, 0o600)
	return home
}

// The host reads the login machine's login from its home: the token, the
// sign-in end, and never the refresh token, in what it returns or in an
// error. Without a file or a login: ErrNoLogin.
func TestHostLogin(t *testing.T) {
	l, err := HostLogin(hostHome(t, loginFile(fakeRefresh)))
	if err != nil || !l.Token.Same(tok()) || l.Ends.UnixMilli() != 1_950_000_000_000 || l.Written.IsZero() {
		t.Fatalf("%+v %v", l.Stamp(), err)
	}
	b, _ := json.Marshal(l)
	if strings.Contains(string(b), "refresh") || strings.Contains(string(b), fakeRefresh) {
		t.Errorf("the refresh token came out: %s", b)
	}
	if _, err := HostLogin(t.TempDir()); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no file: %v", err)
	}
	if _, err := HostLogin(filepath.Join(t.TempDir(), "none")); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no home: %v", err)
	}
	if _, err := HostLogin(hostHome(t, `{"mcpOAuth":{}}`)); !errors.Is(err, ErrNoLogin) {
		t.Errorf("no login: %v", err)
	}
	// A file that is cut, or whose login is not one: an error without
	// what is in it.
	for _, data := range []string{loginFile(fakeRefresh)[:60], strings.Replace(loginFile(fakeRefresh), `"scopes":[`, `"scopes":["`+fakeRefresh+` x",`, 1)} {
		l, err := HostLogin(hostHome(t, data))
		if err == nil || l.AccessToken != "" {
			t.Fatalf("taken: %v", err)
		}
		if strings.Contains(err.Error(), "FAKE-refresh-0001") || strings.Contains(err.Error(), fakeAccess) {
			t.Errorf("the error shows a token: %v", err)
		}
	}
}

// The home is the machine's to write: a symlinked ~/.claude or credentials
// file is refused (it could point at any file of the user), as is what is
// no regular file or too big.
func TestHostLoginHostile(t *testing.T) {
	real := hostHome(t, loginFile(fakeRefresh))
	// ~/.claude is a symlink to a dir with a login.
	home := t.TempDir()
	if err := os.Symlink(filepath.Join(real, ".claude"), filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	if l, err := HostLogin(home); !errors.Is(err, fsutil.ErrSymlinkOnPath) || l.AccessToken != "" {
		t.Errorf("a symlinked ~/.claude: %v", err)
	}
	// The credentials file is a symlink.
	home = t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	if err := os.Symlink(filepath.Join(real, CredFile), filepath.Join(home, CredFile)); err != nil {
		t.Fatal(err)
	}
	if l, err := HostLogin(home); !errors.Is(err, fsutil.ErrSymlinkOnPath) || l.AccessToken != "" {
		t.Errorf("a symlinked credentials file: %v", err)
	}
	// A dir in its place.
	home = t.TempDir()
	os.MkdirAll(filepath.Join(home, CredFile), 0o700)
	if _, err := HostLogin(home); !errors.Is(err, fsutil.ErrNotPlainFile) {
		t.Errorf("a dir: %v", err)
	}
	// Too big, with a login at its start.
	big := loginFile(fakeRefresh) + strings.Repeat(" ", MaxFile)
	if l, err := HostLogin(hostHome(t, big)); !errors.Is(err, fsutil.ErrNotPlainFile) || l.AccessToken != "" {
		t.Errorf("too big: %v", err)
	}
}
