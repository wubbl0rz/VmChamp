// Package minisign makes minisign 2 (SLH-DSA) keys and signatures in Go,
// for tests and the release tooling's tests only: real releases are
// signed by the maintainer's minisign 2 on their own machine. vmchamp
// itself only verifies (internal/upgrade); nothing in the binary
// imports this package.
//
// The formats are minisign 2.0.0's (src/minisign.c), as
// internal/upgrade reads them: a secret key without a password
// (minisign -G -W) is an untrusted comment line and base64 of "SL", the
// kdf "\0\0", the checksum algorithm "B2", the salt (32), opslimit and
// memlimit (8 each), the key ID (8), the SLH-DSA-SHA2-128s secret key
// (64: secret seed, PRF key, public key) and BLAKE2b-256 of "SL", the
// key ID and the secret key (32). A signature is SLH-DSA-SHA2-128s,
// context "minisign", over SHA-256 of the file followed by the trusted
// comment.
package minisign

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudflare/circl/sign/slhdsa"
	"golang.org/x/crypto/blake2b"
)

const (
	alg        = "SL"
	params     = slhdsa.SHA2_128s
	context    = "minisign"
	secretSize = 64
	keyFileLen = 2 + 2 + 2 + 32 + 8 + 8 + 8 + secretSize + 32
)

// SecretKey is a minisign 2 SLH-DSA secret key without a password.
type SecretKey struct {
	ID  [8]byte
	Key slhdsa.PrivateKey
}

// Generate makes a new key with a random key ID.
func Generate() (SecretKey, error) {
	var k SecretKey
	if _, err := rand.Read(k.ID[:]); err != nil {
		return k, err
	}
	_, sk, err := slhdsa.GenerateKey(rand.Reader, params)
	if err != nil {
		return k, err
	}
	k.Key = sk
	return k, nil
}

// checksum is minisign's: BLAKE2b-256 of the algorithm, key ID and key.
func checksum(id [8]byte, sk []byte) [32]byte {
	return blake2b.Sum256(append(append([]byte(alg), id[:]...), sk...))
}

// SecretFile is the key as minisign -G -W writes it.
func (k SecretKey) SecretFile() ([]byte, error) {
	sk, err := k.Key.MarshalBinary()
	if err != nil {
		return nil, err
	}
	if len(sk) != secretSize {
		return nil, fmt.Errorf("secret key of %d bytes, want %d", len(sk), secretSize)
	}
	b := make([]byte, 0, keyFileLen)
	b = append(b, alg...)
	b = append(b, 0, 0)                // kdf: none (no password)
	b = append(b, "B2"...)             // checksum: BLAKE2b
	b = append(b, make([]byte, 48)...) // salt, opslimit, memlimit: unused without kdf
	b = append(b, k.ID[:]...)
	b = append(b, sk...)
	c := checksum(k.ID, sk)
	b = append(b, c[:]...)
	return []byte("untrusted comment: minisign2 encrypted secret key\n" + base64.StdEncoding.EncodeToString(b) + "\n"), nil
}

// PublicLine is the public key's base64 line (as minisign -P takes it,
// and as internal/upgrade's releaseKey holds it).
func (k SecretKey) PublicLine() (string, error) {
	pb, err := k.Key.PublicKey().MarshalBinary()
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(append([]byte(alg), k.ID[:]...), pb...)), nil
}

// PublicFile is the public key as minisign -G writes it.
func (k SecretKey) PublicFile() ([]byte, error) {
	l, err := k.PublicLine()
	if err != nil {
		return nil, err
	}
	return []byte(fmt.Sprintf("untrusted comment: minisign2 public key %X\n%s\n", reverse(k.ID), l)), nil
}

// ParseSecretKey reads a secret key without a password (minisign -G -W
// or SecretFile); its checksum must match.
func ParseSecretKey(data []byte) (SecretKey, error) {
	k := SecretKey{Key: slhdsa.PrivateKey{ID: params}}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
	if err != nil || len(b) != keyFileLen {
		return k, errors.New("not a minisign 2 secret key")
	}
	if string(b[:2]) != alg {
		return k, errors.New("not a minisign 2 (SLH-DSA) secret key")
	}
	if b[2] != 0 || b[3] != 0 {
		return k, errors.New("a secret key with a password: only keys without one (minisign -G -W) are read here")
	}
	copy(k.ID[:], b[54:62])
	sk := b[62 : 62+secretSize]
	if c := checksum(k.ID, sk); !bytes.Equal(c[:], b[62+secretSize:]) {
		return k, errors.New("the secret key's checksum does not match")
	}
	if err := k.Key.UnmarshalBinary(sk); err != nil {
		return k, err
	}
	return k, nil
}

// Sign makes a .minisig2 of msg with the trusted comment.
func (k SecretKey) Sign(msg []byte, trusted string) ([]byte, error) {
	if strings.ContainsAny(trusted, "\r\n") {
		return nil, errors.New("a trusted comment is one line")
	}
	h := sha256.Sum256(msg)
	sig, err := slhdsa.SignRandomized(&k.Key, rand.Reader, slhdsa.NewMessage(append(h[:], trusted...)), []byte(context))
	if err != nil {
		return nil, err
	}
	line := append(append([]byte(alg), k.ID[:]...), sig...)
	return []byte(fmt.Sprintf("untrusted comment: signature from minisign secret key %X\n%s\ntrusted comment: %s\n",
		reverse(k.ID), base64.StdEncoding.EncodeToString(line), trusted)), nil
}

func reverse(id [8]byte) [8]byte {
	for i, j := 0, len(id)-1; i < j; i, j = i+1, j-1 {
		id[i], id[j] = id[j], id[i]
	}
	return id
}
