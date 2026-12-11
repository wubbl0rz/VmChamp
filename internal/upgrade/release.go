// Package upgrade is what vmchamp self upgrade needs: a release's
// signed SHA256SUMS checked with the release key compiled in (minisign
// 2, SLH-DSA),
// its version from the trusted comment, the binary's sum, the
// executable replaced atomically, and whether a package manager owns
// it.
package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/version"
)

// DefaultURL is where releases come from: the files of GitHub's latest
// release.
const DefaultURL = "https://github.com/wubbl0rz/VmChamp/releases/latest/download"

// URLEnv overrides DefaultURL at run time (a mirror, the tests' server):
// harmless, the release key's signature decides what is installed.
const URLEnv = "VMCHAMP_UPGRADE_URL"

// releaseKey is the minisign 2 (SLH-DSA) public key releases are
// signed with: the base64 line of the release key's minisign2.pub
// (docs/dev/release.md). It is public, compiled in and nothing at run
// time replaces it; test builds set a test key by -ldflags
// "-X github.com/wubbl0rz/VmChamp/internal/upgrade.releaseKey=U0…".
// "": that build cannot check a release, self upgrade refuses.
var releaseKey = "U0xfGBbPLWwyTZZ/LSDnvTdr/rksLI3FM5+oNnsp67AfGdtZ8vcFVp7n"

// ErrNoKey is self upgrade's error in a build without releaseKey.
var ErrNoKey = errors.New("this build cannot upgrade itself: install a release")

// Key is the release key.
func Key() (PublicKey, error) {
	if releaseKey == "" {
		return PublicKey{}, ErrNoKey
	}
	pk, err := ParsePublicKey(releaseKey)
	if err != nil {
		return PublicKey{}, fmt.Errorf("the release key of this build: %v", err)
	}
	return pk, nil
}

// BaseURL is where the release's files are: URLEnv's, else DefaultURL.
func BaseURL() string {
	if u := os.Getenv(URLEnv); u != "" {
		return strings.TrimRight(u, "/")
	}
	return DefaultURL
}

// AssetName is the release's binary for this OS and architecture:
// vmchamp-linux-amd64.
func AssetName() string { return "vmchamp-" + runtime.GOOS + "-" + runtime.GOARCH }

// The files of a release beside the binaries.
const (
	SumsName = "SHA256SUMS"
	SigName  = SumsName + ".minisig2"
)

// Release is a release whose SHA256SUMS the release key signed.
type Release struct {
	Version version.V
	Sums    map[string][32]byte // by file name
}

// sizes the small files may have at most: a .minisig2 is about 10.6
// KiB (a 7866-byte signature in base64); minisign allows up to 1 KiB
// of untrusted and 8 KiB of trusted comment.
const (
	sumsLimit = 64 << 10
	sigLimit  = 32 << 10
)

// Fetch fetches SHA256SUMS and its signature from base, checks the
// signature with pk and reads the version off its trusted comment.
func Fetch(ctx context.Context, c *http.Client, base string, pk PublicKey) (*Release, error) {
	sums, err := get(ctx, c, base+"/"+SumsName, sumsLimit)
	if err != nil {
		return nil, err
	}
	sigData, err := get(ctx, c, base+"/"+SigName, sigLimit)
	if err != nil {
		return nil, err
	}
	sig, err := ParseSignature(sigData)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", SigName, err)
	}
	trusted, err := Verify(pk, sums, sig)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", SumsName, err)
	}
	v, err := ParseTrusted(trusted)
	if err != nil {
		return nil, err
	}
	m, err := ParseSums(sums)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", SumsName, err)
	}
	return &Release{Version: v, Sums: m}, nil
}

// ParseTrusted reads the version off a release's trusted comment,
// "vmchamp 1.4.2" (tools/release.sh signs with it).
func ParseTrusted(c string) (version.V, error) {
	rest, ok := strings.CutPrefix(c, "vmchamp ")
	if v, vok := version.Parse(rest); ok && vok {
		return v, nil
	}
	return version.V{}, fmt.Errorf("the signed comment %q is no vmchamp release (want \"vmchamp <version>\")", c)
}

// ParseSums reads sha256sum's lines: "<64 hex>  <name>" (or " *<name>").
func ParseSums(data []byte) (map[string][32]byte, error) {
	m := map[string][32]byte{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		h, name, ok := strings.Cut(line, " ")
		name = strings.TrimPrefix(strings.TrimPrefix(name, " "), "*")
		var sum [32]byte
		b, err := hex.DecodeString(h)
		if !ok || err != nil || len(b) != len(sum) || name == "" {
			return nil, fmt.Errorf("line %d: want \"<sha256>  <name>\"", n)
		}
		copy(sum[:], b)
		m[name] = sum
	}
	return m, sc.Err()
}

// get fetches url, at most limit bytes.
func get(ctx context.Context, c *http.Client, url string, limit int64) ([]byte, error) {
	body, err := Open(ctx, c, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", url, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: larger than %d bytes", url, limit)
	}
	return b, nil
}

// Open fetches url; the caller closes the body.
func Open(ctx context.Context, c *http.Client, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp.Body, nil
}
