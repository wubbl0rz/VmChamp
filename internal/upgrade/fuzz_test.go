package upgrade

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/version"
)

// FuzzVerify: of a signature file and SHA256SUMS as a server sends
// them, only the ones minisign 2 made with the test key verify: the
// file byte for byte, the trusted comment as signed.
func FuzzVerify(f *testing.F) {
	sums, err := os.ReadFile(filepath.Join("testdata", "SHA256SUMS"))
	if err != nil {
		f.Fatal(err)
	}
	pub, err := os.ReadFile(filepath.Join("testdata", "test.pub"))
	if err != nil {
		f.Fatal(err)
	}
	pk, err := ParsePublicKey(string(pub))
	if err != nil {
		f.Fatal(err)
	}
	for _, n := range []string{"SHA256SUMS.minisig2", "notvmchamp.minisig2", "SHA256SUMS.ed25519.minisig"} {
		b, err := os.ReadFile(filepath.Join("testdata", n))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, sums)
	}
	f.Fuzz(func(t *testing.T, sigData, msg []byte) {
		sig, err := ParseSignature(sigData)
		if err != nil {
			return
		}
		c, err := Verify(pk, msg, sig)
		if err != nil {
			return
		}
		if !bytes.Equal(msg, sums) {
			t.Fatalf("another file verifies: %q", msg)
		}
		if c != "vmchamp 1.4.2" && !strings.HasPrefix(c, "timestamp:") {
			t.Fatalf("trusted comment %q verifies", c)
		}
	})
}

// FuzzParsePublicKey: no panic; a key read is the length it must be.
func FuzzParsePublicKey(f *testing.F) {
	for _, n := range []string{"test.pub", "other.pub"} {
		b, err := os.ReadFile(filepath.Join("testdata", n))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(b))
	}
	f.Add(releaseKey)
	f.Add("RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3")
	f.Fuzz(func(t *testing.T, s string) {
		pk, err := ParsePublicKey(s)
		if err != nil {
			return
		}
		b, err := pk.Key.MarshalBinary()
		if err != nil || len(b) != pubKeySize {
			t.Fatalf("%q: key of %d bytes, %v", s, len(b), err)
		}
	})
}

// FuzzParseSums: no panic; every name read has a sum whose hex is in
// the line that names it.
func FuzzParseSums(f *testing.F) {
	sums, err := os.ReadFile(filepath.Join("testdata", "SHA256SUMS"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sums)
	f.Add([]byte(strings.Repeat("a", 64) + " *vmchamp-linux-amd64\r\n\n"))
	f.Add([]byte(strings.Repeat("0", 64) + "  ../x\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := ParseSums(data)
		if err != nil {
			return
		}
		for name, sum := range m {
			if name == "" || !bytes.Contains(bytes.ToLower(data), []byte(hex.EncodeToString(sum[:]))) {
				t.Fatalf("%q: %q %x", data, name, sum)
			}
		}
	})
}

// FuzzParseTrusted: a trusted comment read as a version is
// "vmchamp " and that version's text (a v or build metadata aside);
// version.Parse of its String is the same version.
func FuzzParseTrusted(f *testing.F) {
	for _, s := range []string{"vmchamp 1.4.2", "vmchamp 0.1.0-beta.2", "vmchamp v1.0.0+x", "vmchamp 1.0", "timestamp:1 file:x", "vmchamp 01.0.0", "vmchamp 1.0.0-rc.01"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, c string) {
		v, err := ParseTrusted(c)
		if err != nil {
			return
		}
		if !strings.HasPrefix(c, "vmchamp ") {
			t.Fatalf("%q read as %v", c, v)
		}
		v2, ok := version.Parse(v.String())
		if !ok || v2 != v || version.Compare(v, v2) != 0 {
			t.Fatalf("%q: %v reads again as %v, %v", c, v, v2, ok)
		}
	})
}
