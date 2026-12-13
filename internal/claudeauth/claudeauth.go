// Package claudeauth shares one Claude Code login with the user's machines
// (experimental, vmchamp auth claude): Claude Code in the login machine
// logs in and refreshes; vmchamp hands the machines that opt in (setting
// auth = claude) its access token only, never the refresh token.
//
// Rules (docs: guide/auth.md):
//   - vmchamp never calls Anthropic's token endpoint and never imitates
//     Claude Code's requests: only Claude Code logs in and refreshes.
//   - A Token has no field for the refresh token: FromLogin drops it in the
//     login machine, ParseForward refuses any other field, Install refuses
//     a file that holds one (a machine's own login).
//   - Files are written whole (temp file, rename), mode 0600; symlinks are
//     refused.
//   - No token in output or logs: Token.String says only when it expires.
//   - The sign-in's end (SignInEnds, the refresh token's expiry) is no
//     secret; the host keeps it as a number (SaveEnds) and never hands it
//     to a machine.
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
func (t Token) String() string {
	return fmt.Sprintf("token %s, expires %s", t.ID(), t.Expires().Format(time.RFC3339))
}

// check refuses what no credentials file should get.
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
			return fmt.Errorf("scope %.40q is not a scope", s)
		}
	}
	for _, s := range []string{t.SubscriptionType, t.SubscriptionTypeSource, t.RateLimitTier, t.AccountUUID, t.OrganizationUUID} {
		if !word(s) {
			return fmt.Errorf("%.40q is not a word", s)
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
	t := *f.OAuth
	if err := t.check(); err != nil {
		return Token{}, err
	}
	return t, nil
}

// ParseForward reads a token as the host passes it (Marshal). Any field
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
		return nil, fmt.Errorf("%s is not a regular file (%s): left alone", path, fi.Mode().Type())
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

// Save writes t to the host's file at path (the login's current token),
// whole, mode 0600.
func Save(path string, t Token) error {
	if err := t.check(); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file: left alone", path)
	}
	return fsutil.WriteFile(path, t.Marshal(), 0o600)
}

// Load reads what Save wrote. fs.ErrNotExist: no login.
func Load(path string) (Token, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Token{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxFile {
		return Token{}, fmt.Errorf("%s is not a token file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Token{}, err
	}
	return ParseForward(data)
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

// FormatEnds is t as ParseEnds reads it: Unix milliseconds.
func FormatEnds(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }

// ParseEnds reads a sign-in end as the login machine prints it and the
// host keeps it (FormatEnds): digits only, nothing else gets through.
func ParseEnds(s string) (time.Time, error) {
	s = strings.TrimSuffix(s, "\n")
	if s == "" || len(s) > 16 || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return time.Time{}, fmt.Errorf("%.40q is not a sign-in end", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, fmt.Errorf("%.40q is not a sign-in end", s)
	}
	return time.UnixMilli(n), nil
}

// SaveEnds writes the sign-in end t to the host's file at path, whole,
// mode 0600.
func SaveEnds(path string, t time.Time) error {
	if t.UnixMilli() <= 0 {
		return errors.New("no sign-in end")
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file: left alone", path)
	}
	return fsutil.WriteFile(path, []byte(FormatEnds(t)+"\n"), 0o600)
}

// LoadEnds reads what SaveEnds wrote. fs.ErrNotExist: none known.
func LoadEnds(path string) (time.Time, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return time.Time{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64 {
		return time.Time{}, fmt.Errorf("%s is not a sign-in end file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	return ParseEnds(string(data))
}
