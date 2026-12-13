package claudeauth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "token")
	if err := Save(path, tok()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	got, err := Load(path)
	if err != nil || !got.Same(tok()) {
		t.Fatal(got, err)
	}
	write(t, path, string(tok().Marshal())[:20], 0o600)
	if _, err := Load(path); err == nil {
		t.Error("cut file taken")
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

// The sign-in end comes out of the login machine's file alone, as a
// number; the host keeps it as that number, 0600, and nothing else.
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
	path := filepath.Join(t.TempDir(), "d", "claude-ends")
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := SaveEnds(path, got); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "1950000000000\n" {
		t.Errorf("saved %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if back, err := LoadEnds(path); err != nil || !back.Equal(got) {
		t.Error(back, err)
	}
	// Anything but the number is refused: a token can never pass as one.
	for _, s := range []string{"", fakeRefresh, "1950000000000 " + fakeRefresh, "-1", "0", "12345678901234567"} {
		if _, err := ParseEnds(s); err == nil {
			t.Errorf("ParseEnds(%q) taken", s)
		}
	}
	link := path + ".link"
	os.Symlink(path, link)
	if err := SaveEnds(link, got); err == nil {
		t.Error("symlink written")
	}
}
