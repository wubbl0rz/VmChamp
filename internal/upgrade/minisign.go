package upgrade

// minisign 2's SLH-DSA format (https://jedisct1.github.io/minisign/,
// minisign 2.0.0's src/minisign.c), read here with the standard
// library's SHA-256 and CIRCL's SLH-DSA (FIPS 205): no minisign
// library. Ed25519 keys and signatures (minisign 0.12 and older) are
// refused: SLH-DSA only.
//
// A public key (minisign2.pub) is a base64 line, after an untrusted
// comment line, of "SL" (2 bytes), the key ID (8) and the
// SLH-DSA-SHA2-128s key (32). A signature file (.minisig2) is three
// lines: an untrusted comment; base64 of "SL", the key ID (8) and the
// signature (7856); "trusted comment: " and the comment. The signature
// is SLH-DSA-SHA2-128s, context "minisign", over SHA-256 of the file
// followed by the trusted comment: it covers the comment, so there is
// no global signature line.

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudflare/circl/sign/slhdsa"
)

const (
	// alg is minisign 2's algorithm bytes for SLH-DSA.
	alg = "SL"
	// slhParams is minisign 2's SLH-DSA parameter set.
	slhParams = slhdsa.SHA2_128s
	// slhContext is the FIPS 205 context string minisign 2 signs with.
	slhContext = "minisign"
	// pubKeySize and sigSize are SLH-DSA-SHA2-128s's sizes.
	pubKeySize = 32
	sigSize    = 7856
)

// PublicKey is a minisign 2 SLH-DSA public key.
type PublicKey struct {
	ID  [8]byte
	Key slhdsa.PublicKey
}

// ParsePublicKey reads a minisign 2 public key: the base64 line alone
// (as minisign -P takes it) or the file minisign -G writes.
func ParsePublicKey(s string) (PublicKey, error) {
	pk := PublicKey{Key: slhdsa.PublicKey{ID: slhParams}}
	lines := nonEmptyLines(s)
	if len(lines) == 2 && strings.HasPrefix(lines[0], "untrusted comment:") {
		lines = lines[1:]
	}
	if len(lines) != 1 {
		return pk, errors.New("not a minisign public key: want its base64 line")
	}
	b, err := base64.StdEncoding.DecodeString(lines[0])
	if err != nil || len(b) < 2 {
		return pk, errors.New("not a minisign public key: bad base64")
	}
	if err := checkAlg(b[:2]); err != nil {
		return pk, fmt.Errorf("not a minisign 2 public key: %v", err)
	}
	if len(b) != 2+8+pubKeySize {
		return pk, errors.New("not a minisign public key: bad length")
	}
	copy(pk.ID[:], b[2:10])
	if err := pk.Key.UnmarshalBinary(b[10:]); err != nil {
		return pk, fmt.Errorf("not a minisign public key: %v", err)
	}
	return pk, nil
}

// Signature is a minisign 2 signature file (.minisig2).
type Signature struct {
	KeyID   [8]byte
	Sig     []byte // over SHA-256 of the file and Trusted
	Trusted string // the trusted comment, without "trusted comment: "
}

const trustedPrefix = "trusted comment: "

// ParseSignature reads a minisign 2 signature file (.minisig2).
func ParseSignature(data []byte) (Signature, error) {
	var sig Signature
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	if !strings.HasPrefix(lines[0], "untrusted comment:") || len(lines) < 2 {
		return sig, errors.New("not a minisign signature: want 3 lines, the first an untrusted comment")
	}
	b, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil || len(b) < 2 {
		return sig, errors.New("not a minisign signature: bad base64")
	}
	// The algorithm first: an Ed25519 signature (4 lines) says so.
	if err := checkAlg(b[:2]); err != nil {
		return sig, fmt.Errorf("not a minisign 2 signature: %v", err)
	}
	if len(lines) != 3 {
		return sig, errors.New("not a minisign signature: want 3 lines, the first an untrusted comment")
	}
	if len(b) != 2+8+sigSize {
		return sig, errors.New("not a minisign signature: bad length")
	}
	copy(sig.KeyID[:], b[2:10])
	sig.Sig = b[10:]
	t, ok := strings.CutPrefix(lines[2], trustedPrefix)
	if !ok {
		return sig, errors.New("not a minisign signature: no trusted comment")
	}
	sig.Trusted = t
	return sig, nil
}

// checkAlg accepts SLH-DSA ("SL") only.
func checkAlg(a []byte) error {
	switch string(a) {
	case alg:
		return nil
	case "Ed", "ED":
		return errors.New("an Ed25519 one (minisign 0.12 or older); only SLH-DSA (minisign 2) is taken")
	}
	return fmt.Errorf("algorithm %q", a)
}

// Verify checks that sig is pk's over msg and its trusted comment (one
// SLH-DSA signature covers both: a changed comment fails). It returns
// the trusted comment.
func Verify(pk PublicKey, msg []byte, sig Signature) (string, error) {
	if sig.KeyID != pk.ID {
		return "", fmt.Errorf("signed with another key (%X, not the release key %X)", reverse(sig.KeyID), reverse(pk.ID))
	}
	h := sha256.Sum256(msg)
	signed := append(h[:], sig.Trusted...)
	if !slhdsa.Verify(&pk.Key, slhdsa.NewMessage(signed), sig.Sig, []byte(slhContext)) {
		return "", errors.New("bad signature: the file or its trusted comment is not what the release key signed")
	}
	return sig.Trusted, nil
}

// reverse is a key ID as minisign shows it: little-endian, as a number.
func reverse(id [8]byte) [8]byte {
	for i, j := 0, len(id)-1; i < j; i, j = i+1, j-1 {
		id[i], id[j] = id[j], id[i]
	}
	return id
}

func nonEmptyLines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
