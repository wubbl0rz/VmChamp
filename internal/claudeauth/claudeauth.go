// Package claudeauth reuses one Claude Code login in the user machines
// (experimental, vmchamp auth claude): Claude Code in the login machine
// logs in and refreshes, and it alone keeps the login, in the home of the
// login machine. That home is a dir on the host: vmchamp reads the access
// token there (HostLogin) and hands it to the machines that opt in
// (setting auth = claude), never the refresh token. The host has no copy
// of the token in a file of its own, only its Stamp.
//
// Rules (docs: guide/auth.md):
//   - vmchamp never calls Anthropic's token endpoint and never imitates
//     Claude Code's requests: only Claude Code logs in and refreshes.
//   - A Token has no field for the refresh token: FromLogin drops it as
//     the file is read, ParseForward refuses any other field, Install
//     refuses a file that holds one (a machine's own login).
//   - The host only reads the login machine's file, as a hostile one (no
//     symlink followed, a regular file of the user, a size cap), and never
//     writes into a home: Install and Remove run in the machine, as its
//     user.
//   - Files are written whole (temp file, rename), mode 0600; symlinks are
//     refused.
//   - No token in output or logs: Token.String says only when it expires.
//   - The sign-in end (SignInEnds, the expiry of the refresh token) is no
//     secret; it never goes into a machine.
package claudeauth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// CredFile is Claude Code's credentials file on Linux, relative to the home.
const CredFile = ".claude/.credentials.json"

// oauthKey is the key of the claude.ai login in CredFile. The file holds
// other keys too (connectors' logins): Install and Remove keep them.
const oauthKey = "claudeAiOauth"

// refreshKey is the key no Token, no forwarded JSON and no written file of
// ours ever has.
const refreshKey = "refreshToken"

// MaxFile bounds what is read of a credentials file or a forwarded token.
const MaxFile = 1 << 20

// Token is what a machine gets: the access token, when it expires and its
// scopes (without them Claude Code says "Not logged in"); and what the login
// is, no secrets: without them Claude Code takes it for an API login (its
// default model, "Claude API"). Never the refresh token nor its expiry.
type Token struct {
	AccessToken string   `json:"accessToken"`
	ExpiresAt   int64    `json:"expiresAt"` // Unix milliseconds
	Scopes      []string `json:"scopes"`

	SubscriptionType       string `json:"subscriptionType,omitempty"` // max, pro, ...
	SubscriptionTypeSource string `json:"subscriptionTypeSource,omitempty"`
	RateLimitTier          string `json:"rateLimitTier,omitempty"`
	AccountUUID            string `json:"accountUuid,omitempty"`
	OrganizationUUID       string `json:"organizationUuid,omitempty"`
}

// ErrOwnLogin: the file holds a refresh token, a login of its own; it is
// never overwritten nor removed.
var ErrOwnLogin = errors.New("it holds a login of its own (a refresh token): left alone")

// ErrNoLogin: there is no claude.ai login in the file.
var ErrNoLogin = errors.New("no Claude login in it")

// ErrEmptied: Claude Code found its login ended (its renewal was refused)
// and emptied it: the entry is there without its tokens (seen with 2.1.346
// and 2.1.354). An ErrNoLogin too; after a logout the entry is gone.
var ErrEmptied = fmt.Errorf("%w: Claude Code emptied it, the sign-in ended", ErrNoLogin)

// ErrNotPlain: what is at the path of the credentials file is nothing to
// write to (a symlink, a directory).
var ErrNotPlain = errors.New("not a regular file")

// brokenAfter is how long a credentials file that is no JSON must be
// untouched to count as no login: until then someone may be writing it.
const brokenAfter = time.Minute

// broken tells whether a file last written at mod, which is no JSON, is
// one cut off for good: Claude Code reads no login from it either.
func broken(mod time.Time) bool { return time.Since(mod) > brokenAfter }

// Expires is when t expires.
func (t Token) Expires() time.Time { return time.UnixMilli(t.ExpiresAt) }

// Valid tells whether t is usable for at least margin after now.
func (t Token) Valid(now time.Time, margin time.Duration) bool {
	return t.AccessToken != "" && t.Expires().After(now.Add(margin))
}

// ID is a short fingerprint of the access token for logs: it tells two
// tokens apart without showing either.
func (t Token) ID() string {
	sum := sha256.Sum256([]byte(t.AccessToken))
	return hex.EncodeToString(sum[:4])
}

// String never shows the token.
func (t Token) String() string { return t.Stamp().String() }

// Stamp names a token without showing it: its fingerprint (Token.ID) and
// its expiry. It is all the host ever keeps of one.
type Stamp struct {
	ID        string `json:"id,omitempty"`
	ExpiresAt int64  `json:"expires,omitempty"` // Unix milliseconds
}

// Stamp is t's Stamp.
func (t Token) Stamp() Stamp { return Stamp{ID: t.ID(), ExpiresAt: t.ExpiresAt} }

// Expires is when the token of s expires.
func (s Stamp) Expires() time.Time { return time.UnixMilli(s.ExpiresAt) }

// Valid tells whether the token of s is usable for at least margin after
// now; never for no token.
func (s Stamp) Valid(now time.Time, margin time.Duration) bool {
	return s.ID != "" && s.Expires().After(now.Add(margin))
}

func (s Stamp) String() string {
	return fmt.Sprintf("token %s, expires %s", s.ID, s.Expires().Format(time.RFC3339))
}

// stampID: a fingerprint as Token.ID makes it.
func stampID(s string) bool {
	return len(s) == 8 && !strings.ContainsFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// stampWords is s as two words, "ID EXPIRES".
func stampWords(s Stamp) string {
	return s.ID + " " + strconv.FormatInt(max(s.ExpiresAt, 0), 10)
}

// parseStampWords reads stampWords: nothing else gets through.
func parseStampWords(id, expires string) (Stamp, error) {
	if !stampID(id) || expires == "" || len(expires) > 16 || strings.ContainsFunc(expires, func(r rune) bool { return r < '0' || r > '9' }) {
		return Stamp{}, fmt.Errorf("%.40q is not the fingerprint and expiry of a token", id+" "+expires)
	}
	n, err := strconv.ParseInt(expires, 10, 64)
	if err != nil {
		return Stamp{}, err
	}
	return Stamp{ID: id, ExpiresAt: n}, nil
}

// Held is what a credentials file holds, without a secret: the Stamp of
// its login's access token (zero: none), and whether the login is one of
// its own (a refresh token: the login machine's, or a machine's own login).
type Held struct {
	Stamp
	Own bool
}

// Look tells what the credentials file at path holds. It reads leniently:
// a login Claude Code wrote over (expiresAt 0 after a 401) is a token that
// is not valid, not an error.
func Look(path string) (Held, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Held{}, nil
	}
	if err != nil {
		return Held{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxFile {
		return Held{}, fmt.Errorf("%s is not a credentials file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Held{}, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return Held{}, nil
	}
	keys := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &keys); err != nil {
		if broken(fi.ModTime()) {
			return Held{}, nil
		}
		return Held{}, fmt.Errorf("%s is not a credentials file", path)
	}
	raw, ok := keys[oauthKey]
	if !ok {
		return Held{}, nil
	}
	h := Held{Own: hasRefresh(keys)}
	var o struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   int64  `json:"expiresAt"`
	}
	if json.Unmarshal(raw, &o) == nil && o.AccessToken != "" {
		h.Stamp = Token{AccessToken: o.AccessToken, ExpiresAt: o.ExpiresAt}.Stamp()
	}
	return h, nil
}

// Format is h as ParseHeld reads it: "none", "own", "own ID EXPIRES" or
// "token ID EXPIRES".
func (h Held) Format() string {
	switch {
	case h.ID == "" && h.Own:
		return "own"
	case h.ID == "":
		return "none"
	case h.Own:
		return "own " + stampWords(h.Stamp)
	}
	return "token " + stampWords(h.Stamp)
}

// ParseHeld reads what a machine says its credentials file holds (Format).
func ParseHeld(s string) (Held, error) {
	f := strings.Split(strings.TrimSuffix(s, "\n"), " ")
	switch {
	case len(f) == 1 && f[0] == "none":
		return Held{}, nil
	case len(f) == 1 && f[0] == "own":
		return Held{Own: true}, nil
	case len(f) == 3 && (f[0] == "own" || f[0] == "token"):
		st, err := parseStampWords(f[1], f[2])
		return Held{Stamp: st, Own: f[0] == "own"}, err
	}
	return Held{}, fmt.Errorf("%.40q does not say what a credentials file holds", s)
}

// check refuses what no credentials file should get. Its errors never
// quote what is in the token: they are logged.
func (t Token) check() error {
	switch {
	case t.AccessToken == "":
		return errors.New("no access token")
	case len(t.AccessToken) > 4096 || strings.ContainsFunc(t.AccessToken, func(r rune) bool { return r <= ' ' || r > '~' }):
		return errors.New("the access token is not a token")
	case t.ExpiresAt <= 0:
		return errors.New("no expiry")
	case len(t.Scopes) == 0:
		return errors.New("no scopes")
	}
	for _, s := range t.Scopes {
		if s == "" || !word(s) {
			return errors.New("a scope is not a scope")
		}
	}
	for _, s := range []string{t.SubscriptionType, t.SubscriptionTypeSource, t.RateLimitTier, t.AccountUUID, t.OrganizationUUID} {
		if !word(s) {
			return errors.New("a field is not a word")
		}
	}
	return nil
}

// word: at most 200 printable ASCII characters, no spaces.
func word(s string) bool {
	return len(s) <= 200 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

// Marshal is t as ParseForward reads it.
func (t Token) Marshal() []byte {
	b, _ := json.Marshal(t)
	return b
}

// Same tells whether t and o are the same token.
func (t Token) Same(o Token) bool {
	return bytes.Equal(t.Marshal(), o.Marshal())
}

// Login is the login machine's login as the host reads it (HostLogin):
// its token without the refresh token, when the sign-in ends (zero: the
// file does not say) and when Claude Code last wrote the file.
type Login struct {
	Token
	Ends    time.Time
	Written time.Time
}

// HostLogin reads the login of the login machine from its home on the
// host (home: the machine's home is a dir there), where Claude Code keeps
// it. Only the token leaves this function: the refresh token is dropped
// at once (FromLogin), never returned, never in an error, and what was
// read is wiped. Nothing is written. The machine writes that home, so the
// file is read as hostile (fsutil.ReadBeneath): no symlink below the home
// is followed, and only a regular file of the user within MaxFile is
// read. ErrNoLogin when there is no file or no login in it, ErrEmptied
// (with Written) when its sign-in ended.
func HostLogin(home string) (Login, error) {
	data, written, err := fsutil.ReadBeneath(home, CredFile, MaxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Login{}, ErrNoLogin
	}
	if err != nil {
		return Login{}, err
	}
	defer clear(data)
	t, err := FromLogin(data)
	if errors.Is(err, ErrEmptied) {
		return Login{Written: written}, err
	}
	if err != nil {
		return Login{}, err
	}
	l := Login{Token: t, Written: written}
	if ends, err := SignInEnds(data); err == nil {
		l.Ends = ends
	}
	return l, nil
}

// FromLogin reads the login of the login machine's credentials file (data)
// and returns its token: the refresh token stays behind.
func FromLogin(data []byte) (Token, error) {
	var f struct {
		OAuth *Token `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return Token{}, fmt.Errorf("not a credentials file: %w", err)
	}
	if f.OAuth == nil {
		return Token{}, ErrNoLogin
	}
	if f.OAuth.AccessToken == "" {
		return Token{}, ErrEmptied
	}
	t := *f.OAuth
	if err := t.check(); err != nil {
		return Token{}, err
	}
	return t, nil
}

// ParseForward reads a token as the host passes it (Marshal), in the
// machine that gets it. Any field
// but Token's is refused, so a refresh token can never pass.
func ParseForward(data []byte) (Token, error) {
	if len(data) > MaxFile {
		return Token{}, errors.New("too long")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var t Token
	if err := d.Decode(&t); err != nil {
		return Token{}, fmt.Errorf("not a token: %w", err)
	}
	if d.More() {
		return Token{}, errors.New("not a token: more after it")
	}
	return t, t.check()
}

// readCred reads the credentials file at path: its top-level keys, nil if
// there is none. A symlink or anything but a regular file is refused.
func readCred(path string) (map[string]json.RawMessage, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w (%s): left alone", path, ErrNotPlain, fi.Mode().Type())
	}
	if fi.Size() > MaxFile {
		return nil, fmt.Errorf("%s is too big: left alone", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(data)) == 0 {
		return keys, nil
	}
	if err := json.Unmarshal(data, &keys); err != nil {
		if broken(fi.ModTime()) {
			return map[string]json.RawMessage{}, nil
		}
		return nil, fmt.Errorf("%s is not a credentials file: left alone", path)
	}
	if hasRefresh(keys) {
		return nil, fmt.Errorf("%s: %w", path, ErrOwnLogin)
	}
	return keys, nil
}

// hasRefresh tells whether the login in keys has a refresh token (not
// empty: the spike saw "" and null mean none).
func hasRefresh(keys map[string]json.RawMessage) bool {
	raw, ok := keys[oauthKey]
	if !ok {
		return false
	}
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil {
		// Not ours to judge: keep away from it.
		return true
	}
	var s *string
	r, ok := o[refreshKey]
	if !ok {
		return false
	}
	if json.Unmarshal(r, &s) != nil {
		return true
	}
	return s != nil && *s != ""
}

// Install puts t into the credentials file at path, keeping its other keys,
// as a whole new file of mode 0600. It refuses a file with a refresh token
// (ErrOwnLogin) and a symlink. changed is false when t was there already.
func Install(path string, t Token) (changed bool, err error) {
	if err := t.check(); err != nil {
		return false, err
	}
	keys, err := readCred(path)
	if err != nil {
		return false, err
	}
	if keys == nil {
		keys = map[string]json.RawMessage{}
	}
	if old, ok := keys[oauthKey]; ok {
		var o Token
		if json.Unmarshal(old, &o) == nil && o.Same(t) {
			return false, nil
		}
	}
	keys[oauthKey] = t.Marshal()
	return true, writeCred(path, keys)
}

// Remove takes the login Install put there out of the file at path (the
// file goes when nothing else is in it). A login of its own stays
// (ErrOwnLogin). removed is false when there was none.
func Remove(path string) (removed bool, err error) {
	keys, err := readCred(path)
	if err != nil || keys == nil {
		return false, err
	}
	if _, ok := keys[oauthKey]; !ok {
		return false, nil
	}
	delete(keys, oauthKey)
	if len(keys) == 0 {
		return true, os.Remove(path)
	}
	return true, writeCred(path, keys)
}

func writeCred(path string, keys map[string]json.RawMessage) error {
	if hasRefresh(keys) {
		// Not reached (readCred refuses it, Token has no such field): the last guard.
		return fmt.Errorf("%s: %w", path, ErrOwnLogin)
	}
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(path, data, 0o600)
}

// ErrNoEnds: the login has no sign-in end.
var ErrNoEnds = errors.New("no sign-in end in it")

// SignInEnds reads when the sign-in of the login machine's credentials
// file (data) ends: the refresh token's expiry, refreshTokenExpiresAt
// (Unix milliseconds; "Sign-in ends" of claude auth status --text).
// ErrNoLogin without a login, ErrNoEnds without an end. Nothing else of
// the file comes out of it.
func SignInEnds(data []byte) (time.Time, error) {
	var f struct {
		OAuth *struct {
			Ends int64 `json:"refreshTokenExpiresAt"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return time.Time{}, fmt.Errorf("not a credentials file: %w", err)
	}
	if f.OAuth == nil {
		return time.Time{}, ErrNoLogin
	}
	if f.OAuth.Ends <= 0 {
		return time.Time{}, ErrNoEnds
	}
	return time.UnixMilli(f.OAuth.Ends), nil
}
