package minisign

import (
	"os"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/upgrade"
)

// The test key of internal/upgrade (made by the real minisign 2.0.0
// with -W) is read, its checksum included, and signs what
// internal/upgrade verifies.
func TestRealMinisignKey(t *testing.T) {
	b, err := os.ReadFile("../upgrade/testdata/test.key")
	if err != nil {
		t.Fatal(err)
	}
	k, err := ParseSecretKey(b)
	if err != nil {
		t.Fatal(err)
	}
	pubFile, _ := os.ReadFile("../upgrade/testdata/test.pub")
	line, err := k.PublicLine()
	if err != nil || line != strings.Split(strings.TrimSpace(string(pubFile)), "\n")[1] {
		t.Fatalf("public line %q (%v), want test.pub's", line, err)
	}
	pf, _ := k.PublicFile()
	if string(pf) != string(pubFile) {
		t.Errorf("PublicFile:\n%s\nwant:\n%s", pf, pubFile)
	}
	verifies(t, k, line)
	// A changed checksum is refused.
	bad := []byte(strings.Replace(string(b), "4eF7ifk=", "4eF7ifA=", 1))
	if _, err := ParseSecretKey(bad); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("a key with a wrong checksum: %v", err)
	}
}

func verifies(t *testing.T, k SecretKey, pubLine string) {
	t.Helper()
	msg := []byte("abc  vmchamp-linux-amd64\n")
	sig, err := k.Sign(msg, "vmchamp 1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	pk, err := upgrade.ParsePublicKey(pubLine)
	if err != nil {
		t.Fatal(err)
	}
	s, err := upgrade.ParseSignature(sig)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := upgrade.Verify(pk, msg, s); err != nil || c != "vmchamp 1.2.3" {
		t.Fatalf("verify: %q %v", c, err)
	}
	if _, err := upgrade.Verify(pk, append(msg, 'x'), s); err == nil {
		t.Error("a changed file verified")
	}
}

// A generated key round-trips through its files and signs.
func TestGenerate(t *testing.T) {
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	sf, err := k.SecretFile()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := ParseSecretKey(sf)
	if err != nil {
		t.Fatal(err)
	}
	if k2.ID != k.ID || !k2.Key.Equal(k.Key) {
		t.Fatal("the key read back differs")
	}
	line, _ := k.PublicLine()
	verifies(t, k2, line)
	if _, err := k.Sign([]byte("x"), "a\nb"); err == nil {
		t.Error("a two-line trusted comment was signed")
	}
}
