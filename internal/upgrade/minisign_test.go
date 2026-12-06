package upgrade

// The vectors in testdata were made with minisign 2.0.0 (the official
// release binary) and an SLH-DSA test key pair made for these tests
// only (test.key, without a password: -W):
//
//	minisign -G -W -p test.pub -s test.key
//	minisign -S -s test.key -m SHA256SUMS -t "vmchamp 1.4.2"     # SHA256SUMS.minisig2
//	minisign -S -s test.key -m SHA256SUMS -x notvmchamp.minisig2 # minisign's own comment
//
// other.pub is another SLH-DSA key's (its secret key was thrown away).
// SHA256SUMS.ed25519.minisig is an Ed25519 signature of SHA256SUMS
// (minisign 0.12, prehashed "ED"), which must be refused.

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testKey(t *testing.T, name string) PublicKey {
	t.Helper()
	pk, err := ParsePublicKey(string(readTestdata(t, name)))
	if err != nil {
		t.Fatal(err)
	}
	return pk
}

func goodSig(t *testing.T) Signature {
	t.Helper()
	sig, err := ParseSignature(readTestdata(t, "SHA256SUMS.minisig2"))
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// expectBad: Verify fails with want in its error.
func expectBad(t *testing.T, what string, pk PublicKey, msg []byte, sig Signature, want string) {
	t.Helper()
	if c, err := Verify(pk, msg, sig); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %q, %v; want an error with %q", what, c, err, want)
	}
}

// minisign 2's signature verifies, with its trusted comment. This is
// also the check of what is signed: SLH-DSA-SHA2-128s with the context
// "minisign" over SHA-256 of the file and the trusted comment; any
// other message, context or parameter set fails here.
func TestVerifyGolden(t *testing.T) {
	pk := testKey(t, "test.pub")
	if got, err := Verify(pk, readTestdata(t, "SHA256SUMS"), goodSig(t)); err != nil || got != "vmchamp 1.4.2" {
		t.Errorf("Verify = %q, %v", got, err)
	}
	if want := [8]byte{0xE0, 0x7F, 0x0B, 0xF9, 0x11, 0xC5, 0xE0, 0x5E}; reverse(pk.ID) != want {
		t.Errorf("key ID %X, want test.pub's comment's E07F0BF911C5E05E", reverse(pk.ID))
	}
	// The key alone, as minisign -P takes it.
	line := strings.Split(string(readTestdata(t, "test.pub")), "\n")[1]
	if pk2, err := ParsePublicKey(line); err != nil || pk2.ID != pk.ID || !pk2.Key.Equal(pk.Key) {
		t.Errorf("the base64 line: %v", err)
	}
}

// A changed file fails: a byte more, a byte changed.
func TestTamperedFile(t *testing.T) {
	pk, sig := testKey(t, "test.pub"), goodSig(t)
	msg := readTestdata(t, "SHA256SUMS")
	expectBad(t, "a byte more", pk, append(bytes.Clone(msg), '\n'), sig, "bad signature")
	changed := bytes.Clone(msg)
	changed[0] ^= 1
	expectBad(t, "a byte changed", pk, changed, sig, "bad signature")
}

// The trusted comment is signed with the file: another comment fails.
func TestTamperedTrustedComment(t *testing.T) {
	pk, sig := testKey(t, "test.pub"), goodSig(t)
	msg := readTestdata(t, "SHA256SUMS")
	for _, c := range []string{"vmchamp 9.9.9", "vmchamp 1.4.2 ", "", "vmchamp 1.4.3"} {
		forged := sig
		forged.Trusted = c
		expectBad(t, "comment "+c, pk, msg, forged, "bad signature")
	}
}

// A changed signature fails.
func TestTamperedSignature(t *testing.T) {
	pk, sig := testKey(t, "test.pub"), goodSig(t)
	sig.Sig = bytes.Clone(sig.Sig)
	sig.Sig[len(sig.Sig)/2] ^= 0x80
	expectBad(t, "changed signature", pk, readTestdata(t, "SHA256SUMS"), sig, "bad signature")
}

// Another key fails by its ID, before the signature; with the ID but
// other key bytes, by the signature.
func TestOtherKey(t *testing.T) {
	msg, sig := readTestdata(t, "SHA256SUMS"), goodSig(t)
	other := testKey(t, "other.pub")
	expectBad(t, "other key", other, msg, sig, "signed with another key (E07F0BF911C5E05E, not the release key 3AB24A6C5E9989C8)")
	other.ID = testKey(t, "test.pub").ID
	expectBad(t, "other key with the ID", other, msg, sig, "bad signature")
}

// The key ID is checked: the right key bytes under another ID fail,
// though the signature itself would verify.
func TestWrongKeyID(t *testing.T) {
	pk, sig := testKey(t, "test.pub"), goodSig(t)
	pk.ID[0] ^= 1
	expectBad(t, "wrong key ID", pk, readTestdata(t, "SHA256SUMS"), sig, "signed with another key")
	sig.KeyID = pk.ID // the signature claims it too: the ID is not signed, the key decides
	if _, err := Verify(pk, readTestdata(t, "SHA256SUMS"), sig); err != nil {
		t.Errorf("the ID alone changed on both: %v", err)
	}
}

// Ed25519 (minisign 0.12 and older) is refused: its signatures and
// keys, whatever their key.
func TestEd25519Refused(t *testing.T) {
	_, err := ParseSignature(readTestdata(t, "SHA256SUMS.ed25519.minisig"))
	if err == nil || !strings.Contains(err.Error(), "an Ed25519 one") {
		t.Errorf("Ed25519 signature: %v", err)
	}
	// The same, cut to three lines (no global signature).
	lines := strings.Split(string(readTestdata(t, "SHA256SUMS.ed25519.minisig")), "\n")
	if _, err := ParseSignature([]byte(strings.Join(lines[:3], "\n"))); err == nil || !strings.Contains(err.Error(), "an Ed25519 one") {
		t.Errorf("Ed25519 signature, 3 lines: %v", err)
	}
	// minisign 0.12's test.pub of these tests.
	if _, err := ParsePublicKey("untrusted comment: minisign public key 99F9F9A22B73B2E0\nRWTgsnMrovn5mcX485yy1xm35GjGmHNXmuurde82qhL1r4dUNTOqzyVO\n"); err == nil || !strings.Contains(err.Error(), "an Ed25519 one") {
		t.Errorf("Ed25519 key: %v", err)
	}
}

// minisign's own comment verifies, but is no vmchamp release.
func TestNotVmchampComment(t *testing.T) {
	own, err := ParseSignature(readTestdata(t, "notvmchamp.minisig2"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Verify(testKey(t, "test.pub"), readTestdata(t, "SHA256SUMS"), own)
	if err != nil || !strings.HasPrefix(c, "timestamp:") {
		t.Fatalf("Verify = %q, %v", c, err)
	}
	if _, err := ParseTrusted(c); err == nil || !strings.Contains(err.Error(), "is no vmchamp release") {
		t.Errorf("ParseTrusted(%q): %v", c, err)
	}
}

func TestParseBad(t *testing.T) {
	good := string(readTestdata(t, "SHA256SUMS.minisig2"))
	lines := strings.Split(strings.TrimRight(good, "\n"), "\n")
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	raw, _ := base64.StdEncoding.DecodeString(lines[1])
	alg := func(a string) string { return base64.StdEncoding.EncodeToString(append([]byte(a), raw[2:]...)) }
	for name, s := range map[string]string{
		"empty":           "",
		"2 lines":         strings.Join(lines[:2], "\n"),
		"no untrusted":    strings.Join(append([]string{"hello"}, lines[1:]...), "\n"),
		"not b64":         strings.Join([]string{lines[0], "!!", lines[2]}, "\n"),
		"short sig":       strings.Join([]string{lines[0], b64("SLshort"), lines[2]}, "\n"),
		"long sig":        strings.Join([]string{lines[0], base64.StdEncoding.EncodeToString(append(raw, 0)), lines[2]}, "\n"),
		"algorithm":       strings.Join([]string{lines[0], alg("XX"), lines[2]}, "\n"),
		"no trusted":      strings.Join([]string{lines[0], lines[1], "vmchamp 1.4.2"}, "\n"),
		"a line too many": good + "more\n",
	} {
		if _, err := ParseSignature([]byte(s)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	// CRLF line ends are fine.
	if _, err := ParseSignature([]byte(strings.ReplaceAll(good, "\n", "\r\n"))); err != nil {
		t.Errorf("CRLF: %v", err)
	}
	pub := strings.Split(string(readTestdata(t, "test.pub")), "\n")[1]
	praw, _ := base64.StdEncoding.DecodeString(pub)
	for name, s := range map[string]string{
		"empty":     "",
		"not b64":   "untrusted comment: x\n!!!\n",
		"short":     b64("SLshort"),
		"long":      base64.StdEncoding.EncodeToString(append(praw, 0)),
		"algorithm": base64.StdEncoding.EncodeToString(append([]byte("XX"), praw[2:]...)),
		"two keys":  pub + "\n" + pub + "\n",
	} {
		if _, err := ParsePublicKey(s); err == nil {
			t.Errorf("key %s: parsed", name)
		}
	}
}
