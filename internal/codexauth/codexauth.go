// Package codexauth reuses one login of OpenAI's Codex CLI in the user
// machines (experimental, vmchamp auth codex): Codex in the login machine
// logs in and refreshes, and it alone keeps the login, in the home of the
// login machine. That home is a dir on the host: vmchamp reads the access
// token there (HostLogin) and hands it to the machines that opt in
// (setting auth = codex), never the refresh token. The host has no copy
// of a token in a file of its own, only its Stamp.
//
// Rules (docs: guide/auth.md):
//   - vmchamp never calls an OpenAI endpoint: only the unmodified Codex
//     logs in, refreshes and logs out.
//   - A Token has no field for the refresh token: HostLogin drops it as
//     the file is read, ParseForward refuses any other field, and the
//     file Install writes has the empty one Codex wants there.
//   - A machine's file is ours only in the shape Install writes (mode
//     ModeOurs, an empty refresh token, no API key). Any other file is a
//     login of its own: never overwritten, never removed.
//   - The host only reads the login machine's file, as a hostile one (no
//     symlink followed, a regular file of the user, a size cap), and never
//     writes into a home: Install and Remove run in the machine, as its
//     user.
//   - Files are written whole (temp file, rename), mode 0600; symlinks are
//     refused.
//   - No token in output or logs: Token.String says only when it expires.
package codexauth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// AuthFile is Codex's login file, relative to the home (CODEX_HOME is not
// set by vmchamp).
const AuthFile = ".codex/auth.json"

// ModeLogin is the auth_mode of a ChatGPT login Codex made itself (also
// what a file without auth_mode is). ModeOurs is the one of the file a
// machine gets: Codex then never refreshes and its logout revokes nothing.
const (
	ModeLogin = "chatgpt"
	ModeOurs  = "chatgptAuthTokens"
)

// The keys of the login file that matter here. refreshKey is the one no
// Token and no forwarded JSON ever has; in a machine's file it is "".
const (
	modeKey    = "auth_mode"
	apiKeyKey  = "OPENAI_API_KEY"
	tokensKey  = "tokens"
	lastKey    = "last_refresh"
	refreshKey = "refresh_token"
)

// MaxFile bounds what is read of a login file or a forwarded token.
const MaxFile = 1 << 20

// maxJWT bounds one token.
const maxJWT = 16 << 10

// Tokens are the parts of the login file's tokens object a machine gets.
// A field Codex needs there later is one line here (and its check).
// Never the refresh token.
type Tokens struct {
	IDToken     string `json:"id_token"`
	AccessToken string `json:"access_token"`
	AccountID   string `json:"account_id"`
}

// Token is what a machine gets: the access token (a JWT that says when it
// expires), the id token and the account id (without them Codex refuses
// the file) and when Codex last refreshed (as it wrote it). Never the
// refresh token.
type Token struct {
	Tokens      Tokens `json:"tokens"`
	LastRefresh string `json:"last_refresh"`
}

// Stamp and Held are claudeauth's: a token's fingerprint and expiry, and
// what a login file holds, neither with a secret.
type (
	Stamp = claudeauth.Stamp
	Held  = claudeauth.Held
)

// ParseHeld reads what a machine says its login file holds (Held.Format).
func ParseHeld(s string) (Held, error) { return claudeauth.ParseHeld(s) }

// ErrOwnLogin: the file is a login of its own; it is never overwritten nor
// removed.
var ErrOwnLogin = errors.New("it holds a login of its own: left alone")

// ErrNoLogin: there is no login to hand on in the file.
var ErrNoLogin = errors.New("no Codex login in it")

// ErrNotChatGPT is an ErrNoLogin: Codex is logged in, but not with ChatGPT
// (an API key, another mode): nothing vmchamp hands on.
var ErrNotChatGPT = fmt.Errorf("%w to hand on: Codex is not logged in with ChatGPT there (an API key or another way)", ErrNoLogin)

// claims reads exp and iat (Unix seconds) from the payload of the JWT s,
// without checking its signature, as Codex does. Zero for what is not
// there.
func claims(s string) (exp, iat int64) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return 0, 0
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0, 0
	}
	var c struct {
		Exp float64 `json:"exp"`
		Iat float64 `json:"iat"`
	}
	if json.Unmarshal(b, &c) != nil || c.Exp < 0 || c.Exp > 1e12 || c.Iat < 0 || c.Iat > 1e12 {
		return 0, 0
	}
	return int64(c.Exp), int64(c.Iat)
}

// Expires is when t's access token expires; the zero time if it does not
// say.
func (t Token) Expires() time.Time {
	exp, _ := claims(t.Tokens.AccessToken)
	if exp <= 0 {
		return time.Time{}
	}
	return time.Unix(exp, 0)
}

// Issued is when t's access token was issued; the zero time if it does not
// say.
func (t Token) Issued() time.Time {
	_, iat := claims(t.Tokens.AccessToken)
	if iat <= 0 {
		return time.Time{}
	}
	return time.Unix(iat, 0)
}

// Valid tells whether t is usable for at least margin after now.
func (t Token) Valid(now time.Time, margin time.Duration) bool {
	return t.Tokens.AccessToken != "" && t.Expires().After(now.Add(margin))
}

// ID is a short fingerprint of the access token for logs: it tells two
// tokens apart without showing either.
func (t Token) ID() string {
	sum := sha256.Sum256([]byte(t.Tokens.AccessToken))
	return hex.EncodeToString(sum[:4])
}

// Stamp is t's Stamp.
func (t Token) Stamp() Stamp {
	exp, _ := claims(t.Tokens.AccessToken)
	return Stamp{ID: t.ID(), ExpiresAt: exp * 1000}
}

// String never shows the token.
func (t Token) String() string { return t.Stamp().String() }

// jwtish: three dot parts of printable ASCII without spaces, within maxJWT.
func jwtish(s string) bool {
	if len(s) > maxJWT || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return false
	}
	p := strings.Split(s, ".")
	return len(p) == 3 && p[0] != "" && p[1] != "" && p[2] != ""
}

// check refuses what no login file should get. Its errors never quote what
// is in the token: they are logged.
func (t Token) check() error {
	switch {
	case t.Tokens.AccessToken == "":
		return errors.New("no access token")
	case !jwtish(t.Tokens.AccessToken):
		return errors.New("the access token is not a token")
	case t.Expires().IsZero():
		return errors.New("the access token does not say when it expires")
	case t.Tokens.IDToken == "":
		return errors.New("no id token")
	case !jwtish(t.Tokens.IDToken):
		return errors.New("the id token is not a token")
	case t.Tokens.AccountID == "" || len(t.Tokens.AccountID) > 200 || strings.ContainsFunc(t.Tokens.AccountID, func(r rune) bool { return r <= ' ' || r > '~' }):
		return errors.New("the account id is not a word")
	}
	if _, err := time.Parse(time.RFC3339Nano, t.LastRefresh); err != nil {
		return errors.New("no time of the last refresh")
	}
	return nil
}

// Marshal is t as ParseForward reads it.
func (t Token) Marshal() []byte {
	b, _ := json.Marshal(t)
	return b
}

// Same tells whether t and o are the same token.
func (t Token) Same(o Token) bool { return t == o }

// Login is the login machine's login as the host reads it (HostLogin): its
// token without the refresh token, and when Codex last wrote the file.
type Login struct {
	Token
	Written time.Time
}

// HostLogin reads the login of the login machine from its home on the
// host (home: the machine's home is a dir there), where Codex keeps it.
// Only the Token leaves this function: the refresh token is never decoded
// into a value that leaves it, never returned, never in an error, and what
// was read is wiped. Nothing is written. The machine writes that home, so
// the file is read as hostile (fsutil.ReadBeneath): no symlink below the
// home is followed, and only a regular file of the user within MaxFile is
// read. ErrNoLogin when there is no file or no login in it, ErrNotChatGPT
// (an ErrNoLogin) for a login that is not a ChatGPT one with a refresh
// token.
func HostLogin(home string) (Login, error) {
	data, written, err := fsutil.ReadBeneath(home, AuthFile, MaxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Login{}, ErrNoLogin
	}
	if err != nil {
		return Login{}, err
	}
	defer clear(data)
	t, err := FromLogin(data)
	if err != nil {
		return Login{}, err
	}
	return Login{Token: t, Written: written}, nil
}

// FromLogin reads the login of the login machine's login file (data) and
// returns its token: the refresh token stays behind (it is only looked at
// for being there, and that copy wiped).
func FromLogin(data []byte) (Token, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return Token{}, ErrNoLogin
	}
	keys := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &keys); err != nil {
		return Token{}, errors.New("not a login file of Codex")
	}
	defer wipe(keys)
	toks, refresh, ok := tokensOf(keys)
	defer clear(refresh)
	mode := str(keys[modeKey])
	switch {
	case !ok:
		return Token{}, errors.New("not a login file of Codex")
	case toks == nil && !present(keys[apiKeyKey]) && mode == "":
		return Token{}, ErrNoLogin
	case toks == nil || mode != "" && mode != ModeLogin || !hasString(refresh):
		return Token{}, ErrNotChatGPT
	}
	t := Token{Tokens: *toks, LastRefresh: str(keys[lastKey])}
	if t.Tokens.AccessToken == "" {
		return Token{}, ErrNoLogin
	}
	if err := t.check(); err != nil {
		return Token{}, err
	}
	return t, nil
}

// wipe clears what was decoded of a login file.
func wipe(keys map[string]json.RawMessage) {
	for _, v := range keys {
		clear(v)
	}
}

// tokensOf reads the tokens object of a login file's keys: what a machine
// gets of it (nil: none) and its refresh token as written (JSON; nil:
// none). ok is false when it is no object.
func tokensOf(keys map[string]json.RawMessage) (toks *Tokens, refresh json.RawMessage, ok bool) {
	raw, there := keys[tokensKey]
	if !there || !present(raw) {
		return nil, nil, true
	}
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil || o == nil {
		return nil, nil, false
	}
	refresh = o[refreshKey]
	delete(o, refreshKey)
	defer wipe(o)
	toks = &Tokens{}
	if json.Unmarshal(raw, toks) != nil {
		clear(refresh)
		return nil, nil, false
	}
	return toks, refresh, true
}

// present: a JSON value that is there and not null.
func present(raw json.RawMessage) bool {
	s := bytes.TrimSpace(raw)
	return len(s) > 0 && !bytes.Equal(s, []byte("null"))
}

// hasString: raw is a JSON string that is not empty.
func hasString(raw json.RawMessage) bool {
	s := bytes.TrimSpace(raw)
	return len(s) > 2 && s[0] == '"'
}

// emptyString: raw is the JSON string "".
func emptyString(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte(`""`))
}

// str is raw as a string, "" for anything else.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// ParseForward reads a token as the host passes it (Marshal), in the
// machine that gets it. Any field but Token's is refused, so a refresh
// token can never pass.
func ParseForward(data []byte) (Token, error) {
	if len(data) > MaxFile {
		return Token{}, errors.New("too long")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var t Token
	if err := d.Decode(&t); err != nil {
		// Not the decoder's words: they could quote what came.
		return Token{}, errors.New("not a token: a field that is none of a token's, or no JSON")
	}
	if d.More() {
		return Token{}, errors.New("not a token: more after it")
	}
	return t, t.check()
}

// held is what the login file at path holds: nothing (none), a file of
// ours with its token (ours), or anything else: a login of its own. A
// symlink or anything but a regular file is an error.
type held struct {
	none, ours bool
	t          Token
}

func look(path string) (held, error) {
	// Its directory too: a ~/.codex that is a symlink leads elsewhere.
	if di, err := os.Lstat(filepath.Dir(path)); err == nil && di.Mode()&fs.ModeSymlink != 0 {
		return held{}, fmt.Errorf("%s is a symlink: left alone", filepath.Dir(path))
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return held{none: true}, nil
	}
	if err != nil {
		return held{}, err
	}
	if !fi.Mode().IsRegular() {
		return held{}, fmt.Errorf("%s is not a regular file (%s): left alone", path, fi.Mode().Type())
	}
	if fi.Size() > MaxFile {
		return held{}, nil // not ours to judge: its own
	}
	// Swapped since the Lstat: no symlink is followed, nothing blocks.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return held{}, err
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return held{}, fmt.Errorf("%s is not a regular file: left alone", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil {
		return held{}, err
	}
	defer clear(data)
	if len(data) > MaxFile {
		return held{}, nil // grew meanwhile: its own
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return held{none: true}, nil
	}
	keys := map[string]json.RawMessage{}
	if json.Unmarshal(data, &keys) != nil {
		return held{}, nil
	}
	defer wipe(keys)
	toks, refresh, ok := tokensOf(keys)
	defer clear(refresh)
	// Ours: the mode, the empty refresh token, no API key. All else is a
	// login of its own.
	if !ok || toks == nil || str(keys[modeKey]) != ModeOurs || !emptyString(refresh) || present(keys[apiKeyKey]) && !emptyString(keys[apiKeyKey]) {
		return held{}, nil
	}
	return held{ours: true, t: Token{Tokens: *toks, LastRefresh: str(keys[lastKey])}}, nil
}

// Look tells what the login file at path holds: none, a login of its own
// (Own, without a Stamp: nothing of it is told), or the Stamp of the token
// Install put there.
func Look(path string) (Held, error) {
	h, err := look(path)
	switch {
	case err != nil:
		return Held{}, err
	case h.none:
		return Held{}, nil
	case !h.ours:
		return Held{Own: true}, nil
	case h.t.Tokens.AccessToken == "":
		return Held{}, nil
	}
	return Held{Stamp: h.t.Stamp()}, nil
}

// machineFile is t as the file a machine gets: Codex's login file in the
// mode ModeOurs, with the empty refresh token and the null API key it
// wants there.
func machineFile(t Token) ([]byte, error) {
	b, err := json.Marshal(t.Tokens)
	if err != nil {
		return nil, err
	}
	toks := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &toks); err != nil {
		return nil, err
	}
	toks[refreshKey] = json.RawMessage(`""`)
	last, _ := json.Marshal(t.LastRefresh)
	tb, _ := json.Marshal(toks)
	return json.Marshal(map[string]json.RawMessage{
		modeKey:   json.RawMessage(`"` + ModeOurs + `"`),
		apiKeyKey: json.RawMessage("null"),
		tokensKey: tb,
		lastKey:   last,
	})
}

// Install puts t into the login file at path, as a whole new file of mode
// 0600. It refuses a file that is not of this shape (ErrOwnLogin) and a
// symlink. changed is false when t was there already.
func Install(path string, t Token) (changed bool, err error) {
	if err := t.check(); err != nil {
		return false, err
	}
	h, err := look(path)
	switch {
	case err != nil:
		return false, err
	case !h.none && !h.ours:
		return false, fmt.Errorf("%s: %w", path, ErrOwnLogin)
	case h.ours && h.t.Same(t):
		return false, nil
	}
	data, err := machineFile(t)
	if err != nil {
		return false, err
	}
	defer clear(data)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	return true, fsutil.WriteFile(path, data, 0o600)
}

// Remove deletes the login file at path when it is the one Install put
// there. (Between the look and the change, here and in Install, a codex
// login that ends in just those milliseconds would lose its file.) A login of its own stays (ErrOwnLogin). removed is false when
// there was none.
func Remove(path string) (removed bool, err error) {
	h, err := look(path)
	switch {
	case err != nil:
		return false, err
	case h.none:
		// An empty file is nobody's login: it stays.
		return false, nil
	case !h.ours:
		return false, fmt.Errorf("%s: %w", path, ErrOwnLogin)
	}
	return true, os.Remove(path)
}
