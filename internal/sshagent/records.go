// Package sshagent is vmchamp's own ssh agent (vmchamp auth ssh, auth =
// ssh): an OpenSSH ssh-agent on the host per setup (Upstream) that holds
// the keys the user added with vmchamp auth ssh add, and a filtering
// proxy per machine (Proxy) that its bridge serves and the machine's ssh
// entry forwards (ForwardAgent <socket>). A machine sees and uses only
// the keys of its setting ssh_keys; keys with :confirm ask the user
// first (Confirm), out of band: a notification with buttons, or code
// words typed into the machine (Words).
//
// vmchamp never reads a private key: ssh-add loads it and asks for its
// passphrase itself. What vmchamp records of a key (Record: its name,
// path and public key's fingerprint) holds no secret.
package sshagent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
)

// Record is what vmchamp knows of a key of vmchamp auth ssh: its name
// (settings.CheckSSHKeyName), the private key's path on the host
// (absolute, clean) and the SHA256 fingerprint of its public key, pinned
// when it was added: a key file with another key is not loaded.
type Record struct {
	Name        string
	Path        string
	Fingerprint string
}

// Records are the records of one setup, a file NAME.toml each in Dir
// (0700; the files 0600).
type Records struct{ Dir string }

// recordExt ends a record's file.
const recordExt = ".toml"

// file is name's record file; name must be checked.
func (r Records) file(name string) string { return filepath.Join(r.Dir, name+recordExt) }

// ErrNoRecord is Get's error for a name without a record.
var ErrNoRecord = errors.New("no such key")

// Get reads name's record.
func (r Records) Get(name string) (Record, error) {
	if err := settings.CheckSSHKeyName(name); err != nil {
		return Record{}, err
	}
	b, err := os.ReadFile(r.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, fmt.Errorf("%s: %w", name, ErrNoRecord)
	}
	if err != nil {
		return Record{}, err
	}
	m, err := tomlkv.Decode(b)
	if err != nil {
		return Record{}, fmt.Errorf("%s: %w", r.file(name), err)
	}
	rec := Record{Name: name}
	rec.Path, _ = m["path"].(string)
	rec.Fingerprint, _ = m["fingerprint"].(string)
	if !filepath.IsAbs(rec.Path) || filepath.Clean(rec.Path) != rec.Path || !strings.HasPrefix(rec.Fingerprint, "SHA256:") {
		return Record{}, fmt.Errorf("%s: no valid path and fingerprint", r.file(name))
	}
	return rec, nil
}

// All are every record, by name; records that do not read are skipped.
func (r Records) All() ([]Record, error) {
	ents, err := os.ReadDir(r.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []Record
	for _, e := range ents {
		n, ok := strings.CutSuffix(e.Name(), recordExt)
		if !ok || settings.CheckSSHKeyName(n) != nil {
			continue
		}
		if rec, err := r.Get(n); err == nil {
			recs = append(recs, rec)
		}
	}
	slices.SortFunc(recs, func(a, b Record) int { return strings.Compare(a.Name, b.Name) })
	return recs, nil
}

// Put writes rec (checked).
func (r Records) Put(rec Record) error {
	if err := settings.CheckSSHKeyName(rec.Name); err != nil {
		return err
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(r.Dir, 0o700); err != nil {
		return err
	}
	b := "# vmchamp auth ssh: a key of the vmchamp ssh agent (no secret: its path and fingerprint)\n" +
		"path = " + tomlkv.Quote(rec.Path) + "\n" +
		"fingerprint = " + tomlkv.Quote(rec.Fingerprint) + "\n"
	return fsutil.WriteFile(r.file(rec.Name), []byte(b), 0o600)
}

// Drop removes name's record; none is no error.
func (r Records) Drop(name string) error {
	if err := settings.CheckSSHKeyName(name); err != nil {
		return err
	}
	err := os.Remove(r.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// PublicKey reads the public key of the private key file path: path.pub,
// which ssh-keygen writes beside it. Without it, the error says how to
// make it (ssh-keygen -y asks for the passphrase: the user's choice).
func PublicKey(path string) (ssh.PublicKey, error) {
	b, err := os.ReadFile(path + ".pub")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no %s.pub beside the key: ssh-keygen -y -f %s > %s.pub", path, path, path)
	}
	if err != nil {
		return nil, err
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		return nil, fmt.Errorf("%s.pub: %w", path, err)
	}
	return pk, nil
}

// Fingerprint is pk's SHA256 fingerprint, as ssh-add -l shows it.
func Fingerprint(pk ssh.PublicKey) string { return ssh.FingerprintSHA256(pk) }

// KeyType is pk's type in short: ed25519, rsa, ecdsa, ed25519-sk, ...
func KeyType(pk ssh.PublicKey) string {
	t := strings.TrimPrefix(pk.Type(), "ssh-")
	t = strings.TrimSuffix(t, "@openssh.com")
	switch {
	case strings.HasPrefix(t, "ecdsa-sha2-"):
		return "ecdsa"
	case strings.HasPrefix(t, "sk-ecdsa-"):
		return "ecdsa-sk"
	case t == "sk-ed25519":
		return "ed25519-sk"
	}
	return t
}
