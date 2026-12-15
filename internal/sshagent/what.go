package sshagent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// Use is what a sign request of a machine is for, as far as its data
// says: a signature (SSHSIG, ssh-keygen -Y sign: git's commits and tags)
// in a namespace, or an ssh login as a user. Only Kind and Namespace of
// a signature, and User of a login, come from the machine; Host comes
// from a session binding the proxy checked (BindHost), "" without one.
type Use struct {
	Kind      string // UseSig, UseLogin or UseOther
	Namespace string // UseSig: "git", "file", ...
	User      string // UseLogin: the user name the login is for
	Host      string // UseLogin: the checked destination, "" unknown
}

// The kinds of a Use.
const (
	UseSig   = "signature"
	UseLogin = "login"
	UseOther = "other"
)

// String says the use in a few words for the question and the log:
// "sign a git commit or tag", "log in as git@github.com", "sign file
// data" (another namespace), "sign data" (neither: ssh-add -T, say).
func (u Use) String() string {
	switch u.Kind {
	case UseSig:
		if u.Namespace == "git" {
			return "sign a git commit or tag"
		}
		return "sign " + u.Namespace + " data"
	case UseLogin:
		who := u.User
		if u.Host != "" {
			who += "@" + u.Host
		} else {
			who += " at an unknown host"
		}
		return "log in as " + who
	}
	return "sign data"
}

// With is the use with the key named, for the question's title: "sign
// with github" (not "sign data with github": shorter, says the same),
// "log in as git@github.com with github".
func (u Use) With(key string) string {
	if u.Kind != UseSig && u.Kind != UseLogin {
		return "sign with " + key
	}
	return u.String() + " with " + key
}

// maxField bounds a name read from sign data for the question.
const maxField = 64

// What reads a sign request's data. sid, if not nil, is the session id
// a checked session binding of the connection named, with host its
// destination: a login whose data has that session id gets host.
func What(data []byte, sid []byte, host string) Use {
	if ns, ok := sigNamespace(data); ok {
		return Use{Kind: UseSig, Namespace: ns}
	}
	if s, user, ok := loginUser(data); ok {
		u := Use{Kind: UseLogin, User: user}
		if sid != nil && bytes.Equal(s, sid) {
			u.Host = host
		}
		return u
	}
	return Use{Kind: UseOther}
}

// sigNamespace reads the namespace of SSHSIG data (PROTOCOL.sshsig: the
// magic, then string namespace, string reserved, string hash_algorithm,
// string H(message)).
func sigNamespace(data []byte) (string, bool) {
	rest, ok := bytes.CutPrefix(data, []byte("SSHSIG"))
	if !ok {
		return "", false
	}
	ns, rest, ok := sshString(rest)
	if !ok {
		return "", false
	}
	for range 3 {
		if _, rest, ok = sshString(rest); !ok {
			return "", false
		}
	}
	if len(rest) != 0 {
		return "", false
	}
	return printable(ns), true
}

// loginUser reads RFC 4252's publickey request: string session id, byte
// SSH_MSG_USERAUTH_REQUEST (50), string user, string service, string
// "publickey", bool true, string algorithm, string key.
func loginUser(data []byte) (sid []byte, user string, ok bool) {
	sid, rest, ok := sshString(data)
	if !ok || len(rest) < 1 || rest[0] != 50 {
		return nil, "", false
	}
	u, rest, ok := sshString(rest[1:])
	if !ok {
		return nil, "", false
	}
	if _, rest, ok = sshString(rest); !ok {
		return nil, "", false
	}
	m, rest, ok := sshString(rest)
	if !ok || string(m) != "publickey" || len(rest) < 1 || rest[0] != 1 {
		return nil, "", false
	}
	return sid, printable(u), true
}

// sshString cuts an SSH string (uint32 length, bytes) off b.
func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// printable is b as text for the question: printable runes only, at most
// maxField of them, else "?".
func printable(b []byte) string {
	var sb strings.Builder
	n := 0
	for _, r := range string(b) {
		if n == maxField {
			sb.WriteString("…")
			break
		}
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) || unicode.IsSpace(r) {
			r = '?'
		}
		sb.WriteRune(r)
		n++
	}
	if sb.Len() == 0 {
		return "?"
	}
	return sb.String()
}

// Binding is a checked session-bind@openssh.com of a connection: the
// destination's host key and the session id it signed.
type Binding struct {
	HostKey   ssh.PublicKey
	SessionID []byte
	Forwarded bool
}

// ParseBind reads and checks a session-bind@openssh.com extension's
// contents (PROTOCOL.agent: string hostkey, string session identifier,
// string signature, bool is_forwarding): the signature must be the host
// key's over the session id. A binding that does not check is an error.
func ParseBind(contents []byte) (Binding, error) {
	hk, rest, ok := sshString(contents)
	if !ok {
		return Binding{}, errors.New("session-bind: no host key")
	}
	sid, rest, ok := sshString(rest)
	if !ok || len(sid) == 0 || len(sid) > 64 {
		return Binding{}, errors.New("session-bind: no session id")
	}
	sigb, rest, ok := sshString(rest)
	if !ok || len(rest) != 1 {
		return Binding{}, errors.New("session-bind: malformed")
	}
	pk, err := ssh.ParsePublicKey(hk)
	if err != nil {
		return Binding{}, fmt.Errorf("session-bind: host key: %w", err)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(sigb, &sig); err != nil {
		return Binding{}, fmt.Errorf("session-bind: signature: %w", err)
	}
	if err := pk.Verify(sid, &sig); err != nil {
		return Binding{}, fmt.Errorf("session-bind: the host key did not sign it: %w", err)
	}
	return Binding{HostKey: pk, SessionID: sid, Forwarded: rest[0] != 0}, nil
}
