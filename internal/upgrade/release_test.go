package upgrade

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/version"
)

func TestParseTrusted(t *testing.T) {
	for in, want := range map[string]string{"vmchamp 1.4.2": "1.4.2", "vmchamp v2.0.0": "2.0.0", "vmchamp 1.5.0-rc.1": "1.5.0-rc.1"} {
		if v, err := ParseTrusted(in); err != nil || v.String() != want {
			t.Errorf("%q: %v, %v", in, v, err)
		}
	}
	for _, in := range []string{"", "vmchamp", "vmchamp ", "vmchamp 1.4", "vmchamp 1.4.2 extra", "other 1.4.2", "vmchamp  1.4.2", "timestamp:1 file:SHA256SUMS hashed", " vmchamp 1.4.2"} {
		if v, err := ParseTrusted(in); err == nil {
			t.Errorf("%q: %v, want an error", in, v)
		}
	}
}

func TestParseSums(t *testing.T) {
	a := sha256.Sum256([]byte("a"))
	m, err := ParseSums([]byte(hexOf(a) + "  vmchamp-linux-amd64\n" + hexOf(a) + " *vmchamp-linux-arm64\r\n\n"))
	if err != nil || len(m) != 2 || m["vmchamp-linux-amd64"] != a || m["vmchamp-linux-arm64"] != a {
		t.Errorf("ParseSums = %v, %v", m, err)
	}
	for _, in := range []string{"xyz  name\n", hexOf(a)[:60] + "  name\n", hexOf(a) + "\n", hexOf(a) + "  \n"} {
		if _, err := ParseSums([]byte(in)); err == nil {
			t.Errorf("%q: parsed", in)
		}
	}
}

func hexOf(b [32]byte) string {
	const digits = "0123456789abcdef"
	var s strings.Builder
	for _, c := range b {
		s.WriteByte(digits[c>>4])
		s.WriteByte(digits[c&15])
	}
	return s.String()
}

// The release key compiled in is minisign 2's SLH-DSA key 4D326C2DCF16185F.
func TestReleaseKey(t *testing.T) {
	pk, err := Key()
	if err != nil {
		t.Fatal(err)
	}
	if want := [8]byte{0x4D, 0x32, 0x6C, 0x2D, 0xCF, 0x16, 0x18, 0x5F}; reverse(pk.ID) != want {
		t.Errorf("release key ID %X", reverse(pk.ID))
	}
}

// Without a key: ErrNoKey; a key in the build is read (test.pub's line).
func TestKey(t *testing.T) {
	defer func(k string) { releaseKey = k }(releaseKey)
	releaseKey = ""
	if _, err := Key(); !errors.Is(err, ErrNoKey) || err.Error() != "this build cannot upgrade itself: install a release" {
		t.Errorf("no key: %v", err)
	}
	releaseKey = "U0xe4MUR+Qt/4I8n4eVOHTLJaBwb4/7WErzeyelDhj4Zb6k00XAYqfua"
	if pk, err := Key(); err != nil || pk.ID != testKey(t, "test.pub").ID {
		t.Errorf("test key: %v", err)
	}
	for _, k := range []string{"nonsense", "RWTgsnMrovn5mcX485yy1xm35GjGmHNXmuurde82qhL1r4dUNTOqzyVO"} {
		releaseKey = k
		if _, err := Key(); err == nil {
			t.Errorf("%s: a bad key must fail", k)
		}
	}
}

func TestBaseURL(t *testing.T) {
	t.Setenv(URLEnv, "")
	if BaseURL() != DefaultURL {
		t.Error(BaseURL())
	}
	t.Setenv(URLEnv, "http://127.0.0.1:1234/rel/")
	if BaseURL() != "http://127.0.0.1:1234/rel" {
		t.Error(BaseURL())
	}
}

// Fetch takes a release whose sums the key signed, with its version;
// a changed SHA256SUMS, an Ed25519 signature, a missing file, an
// unsigned comment or a huge signature fail.
func TestFetch(t *testing.T) {
	pk := testKey(t, "test.pub")
	files := map[string][]byte{SumsName: readTestdata(t, "SHA256SUMS"), SigName: readTestdata(t, "SHA256SUMS.minisig2")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	ctx := context.Background()
	rel, err := Fetch(ctx, srv.Client(), srv.URL, pk)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := version.Parse("1.4.2"); rel.Version != want || len(rel.Sums) != 2 || rel.Sums["vmchamp-linux-amd64"] != sha256.Sum256([]byte("amd64 binary\n")) {
		t.Errorf("Fetch = %+v", rel)
	}
	files[SumsName] = append(readTestdata(t, "SHA256SUMS"), "0000000000000000000000000000000000000000000000000000000000000000  evil\n"...)
	if _, err := Fetch(ctx, srv.Client(), srv.URL, pk); err == nil || !strings.Contains(err.Error(), "SHA256SUMS: bad signature") {
		t.Errorf("changed sums: %v", err)
	}
	files[SumsName] = readTestdata(t, "SHA256SUMS")
	files[SigName] = readTestdata(t, "SHA256SUMS.ed25519.minisig")
	if _, err := Fetch(ctx, srv.Client(), srv.URL, pk); err == nil || !strings.Contains(err.Error(), "SHA256SUMS.minisig2: not a minisign 2 signature: an Ed25519 one") {
		t.Errorf("Ed25519 signature: %v", err)
	}
	files[SigName] = readTestdata(t, "notvmchamp.minisig2")
	if _, err := Fetch(ctx, srv.Client(), srv.URL, pk); err == nil || !strings.Contains(err.Error(), "no vmchamp release") {
		t.Errorf("minisign's comment: %v", err)
	}
	delete(files, SigName)
	if _, err := Fetch(ctx, srv.Client(), srv.URL, pk); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no signature: %v", err)
	}
	files[SigName] = make([]byte, sigLimit+1)
	if _, err := Fetch(ctx, srv.Client(), srv.URL, pk); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("huge signature: %v", err)
	}
}
