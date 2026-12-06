//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/slhdsa"
)

// TestSelfUpgrade: vmchamp self upgrade against a fake release on a
// local HTTP server, signed with the test key (internal/upgrade/
// testdata/test.key, minisign 2 SLH-DSA), by vmchamp builds with that
// key compiled in (-ldflags, as only test builds do). A newer release
// installs and the new binary runs and says its version; a bad
// signature, another key, a changed binary, a binary missing from the
// sums, an older release, a package manager's binary and an unwritable
// directory are refused, and after each refusal the directory is as it
// was; the same version is up to date; --check changes nothing; the
// suite's build (the real release key) refuses the test key. No machine.
func TestSelfUpgrade(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(live.root, "selfupgrade")
	key := readSecretKey(t, filepath.Join(root, "internal/upgrade/testdata/test.key"))
	pub := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(root, "internal/upgrade/testdata/test.pub"))), "\n")[1]

	// The installed one (1.0.0), the release (1.1.0) and a development
	// build (no version), all with the test key.
	builds := filepath.Join(dir, "builds")
	oldBin, newBin, devBin := filepath.Join(builds, "vmchamp-1.0.0"), filepath.Join(builds, "vmchamp-1.1.0"), filepath.Join(builds, "vmchamp-dev")
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i, b := range []struct{ out, ver string }{{oldBin, "1.0.0"}, {newBin, "1.1.0"}, {devBin, ""}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = keyBuild(root, b.out, b.ver, pub)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	oldData, newData := readFile(t, oldBin), readFile(t, newBin)
	asset := "vmchamp-" + runtime.GOOS + "-" + runtime.GOARCH

	// The fake release: what srv serves, changed by each case.
	var mu sync.Mutex
	files := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	serve := func(sums, sig, binary []byte) {
		mu.Lock()
		defer mu.Unlock()
		files = map[string][]byte{"SHA256SUMS": sums, "SHA256SUMS.minisig2": sig}
		if binary != nil {
			files[asset] = binary
		}
	}
	sumsOf := func(names map[string]string) []byte {
		var b bytes.Buffer
		for name, data := range names {
			h := sha256.Sum256([]byte(data))
			fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h[:]), name)
		}
		return b.Bytes()
	}
	release := func(ver string, binary string) {
		sums := sumsOf(map[string]string{asset: binary, "vmchamp-other-arch": "x"})
		serve(sums, key.sign(t, sums, "vmchamp "+ver), []byte(binary))
	}

	// Where the installed vmchamp is: its own directory, put back
	// before each case.
	install := func(binDir string) string {
		t.Helper()
		os.Chmod(binDir, 0o755)
		os.RemoveAll(binDir)
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(binDir, "vmchamp")
		if err := os.WriteFile(p, []byte(oldData), 0o751); err != nil {
			t.Fatal(err)
		}
		return p
	}
	binDir := filepath.Join(dir, "bin")
	run := func(bin string, args ...string) (string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"self", "upgrade"}, args...)...)
		cmd.Env = append(live.environ(""), "VMCHAMP_UPGRADE_URL="+srv.URL)
		cmd.Stdin = nil
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("%s: %v", bin, err)
		}
		t.Logf("$ %s self upgrade %s (exit %d)\n%s", filepath.Base(bin), strings.Join(args, " "), code, out)
		return string(out), code
	}
	// refused: the run fails saying want, and binDir is as it was.
	refused := func(t *testing.T, bin, want string, args ...string) {
		before := dirState(t, filepath.Dir(bin))
		out, code := run(bin, args...)
		if code == 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d, want a refusal with %q:\n%s", code, want, out)
		}
		if after := dirState(t, filepath.Dir(bin)); after != before {
			t.Errorf("the directory changed:\nbefore %s\nafter  %s", before, after)
		}
	}

	t.Run("the real release key", func(t *testing.T) {
		release("1.1.0", newData)
		refused(t, live.bin, "signed with another key (E07F0BF911C5E05E, not the release key 4D326C2DCF16185F)", "--check")
	})
	t.Run("bad signature", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		mu.Lock()
		files["SHA256SUMS"] = append(bytes.Clone(files["SHA256SUMS"]), "0000000000000000000000000000000000000000000000000000000000000000  extra\n"...)
		mu.Unlock()
		refused(t, bin, "SHA256SUMS: bad signature: the file or its trusted comment is not what the release key signed")
	})
	t.Run("changed trusted comment", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		mu.Lock()
		files["SHA256SUMS.minisig2"] = bytes.Replace(files["SHA256SUMS.minisig2"], []byte("trusted comment: vmchamp 1.1.0"), []byte("trusted comment: vmchamp 9.0.0"), 1)
		mu.Unlock()
		refused(t, bin, "SHA256SUMS: bad signature")
	})
	t.Run("an Ed25519 signature", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		mu.Lock()
		files["SHA256SUMS.minisig2"] = []byte(readFile(t, filepath.Join(root, "internal/upgrade/testdata/SHA256SUMS.ed25519.minisig")))
		mu.Unlock()
		refused(t, bin, "not a minisign 2 signature: an Ed25519 one")
	})
	t.Run("another key", func(t *testing.T) {
		bin := install(binDir)
		other := newTestKey(t)
		sums := sumsOf(map[string]string{asset: newData})
		serve(sums, other.sign(t, sums, "vmchamp 1.1.0"), []byte(newData))
		refused(t, bin, "signed with another key")
	})
	t.Run("changed binary", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		mu.Lock()
		files[asset] = append([]byte(newData), 0)
		mu.Unlock()
		refused(t, bin, asset+"'s sha256 is not the one SHA256SUMS has: the binary is not the signed one")
	})
	t.Run("binary not in the sums", func(t *testing.T) {
		bin := install(binDir)
		sums := sumsOf(map[string]string{"vmchamp-other-arch": "x"})
		serve(sums, key.sign(t, sums, "vmchamp 1.1.0"), []byte(newData))
		refused(t, bin, "vmchamp 1.1.0 has no "+asset+" in its SHA256SUMS: none for "+runtime.GOOS+"/"+runtime.GOARCH)
	})
	t.Run("older release", func(t *testing.T) {
		bin := install(binDir)
		release("0.9.0", newData)
		refused(t, bin, "is vmchamp 0.9.0, older than this 1.0.0: no downgrade")
	})
	t.Run("not a vmchamp comment", func(t *testing.T) {
		bin := install(binDir)
		sums := sumsOf(map[string]string{asset: newData})
		serve(sums, key.sign(t, sums, "timestamp:1796501097\tfile:SHA256SUMS\thashed"), []byte(newData))
		refused(t, bin, "is no vmchamp release")
	})
	t.Run("same version", func(t *testing.T) {
		bin := install(binDir)
		release("1.0.0", oldData)
		before := dirState(t, binDir)
		out, code := run(bin)
		if code != 0 || !strings.Contains(out, "vmchamp 1.0.0 is up to date: the newest release") {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if dirState(t, binDir) != before {
			t.Error("the directory changed")
		}
	})
	t.Run("package manager", func(t *testing.T) {
		cellar := filepath.Join(dir, "Cellar", "vmchamp", "1.0.0", "bin")
		bin := install(cellar)
		release("1.1.0", newData)
		refused(t, bin, bin+" is installed by Homebrew: update it with brew upgrade vmchamp")
	})
	t.Run("unwritable dir", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes anywhere")
		}
		bin := install(binDir)
		release("1.1.0", newData)
		if err := os.Chmod(binDir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(binDir, 0o755)
		refused(t, bin, "cannot replace "+bin+": "+binDir+" is not writable for you (permission denied)")
	})
	t.Run("check", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		before := dirState(t, binDir)
		out, code := run(bin, "--check")
		if code != 0 || !strings.Contains(out, "vmchamp 1.1.0 is out, this is 1.0.0") || !strings.Contains(out, "vmchamp self upgrade installs it") {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if dirState(t, binDir) != before {
			t.Error("--check changed the directory")
		}
	})
	t.Run("newer installs", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		out, code := run(bin)
		if code != 0 || !strings.Contains(out, "upgraded vmchamp 1.0.0 → 1.1.0 · "+bin) || !strings.Contains(out, "machines get the new vmchamp at their next start") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		es, _ := os.ReadDir(binDir)
		fi, err := os.Stat(bin)
		if len(es) != 1 || err != nil || fi.Mode().Perm() != 0o751 || readFile(t, bin) != newData {
			t.Errorf("after: %d files, mode %v, %v, the release's binary: %v", len(es), fi.Mode(), err, readFile(t, bin) == newData)
		}
		// The new one runs and knows itself.
		out, code = run(bin)
		if code != 0 || !strings.Contains(out, "vmchamp 1.1.0 is up to date") {
			t.Errorf("the new binary: exit %d:\n%s", code, out)
		}
	})
	t.Run("from a development build", func(t *testing.T) {
		bin := install(binDir)
		if err := os.WriteFile(bin, []byte(readFile(t, devBin)), 0o755); err != nil {
			t.Fatal(err)
		}
		release("1.1.0", newData)
		out, code := run(bin, "--check")
		if code != 0 || !strings.Contains(out, "vmchamp 1.1.0 is out, this is a development build (dev") || !strings.Contains(out, "), not a release") {
			t.Errorf("--check: exit %d:\n%s", code, out)
		}
		out, code = run(bin)
		if code != 0 || !strings.Contains(out, "upgraded vmchamp dev") || !strings.Contains(out, "→ 1.1.0") || readFile(t, bin) != newData {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
	t.Run("through a link", func(t *testing.T) {
		bin := install(binDir)
		link := filepath.Join(dir, "linkdir", "vmchamp")
		os.RemoveAll(filepath.Dir(link))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(bin, link); err != nil {
			t.Fatal(err)
		}
		release("1.1.0", newData)
		if out, code := run(link); code != 0 || !strings.Contains(out, "("+bin+")") {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if target, err := os.Readlink(link); err != nil || target != bin || readFile(t, bin) != newData {
			t.Errorf("the link is %q (%v), the target the release's: %v", target, err, readFile(t, bin) == newData)
		}
	})
	// minisign 2 itself takes what the test signs, where it is installed.
	if mini, err := exec.LookPath("minisign"); err == nil && minisign2(mini) {
		sums := sumsOf(map[string]string{asset: newData})
		f := filepath.Join(dir, "SHA256SUMS")
		os.WriteFile(f, sums, 0o644)
		os.WriteFile(f+".minisig2", key.sign(t, sums, "vmchamp 1.1.0"), 0o644)
		if out, err := exec.Command(mini, "-V", "-P", pub, "-m", f).CombinedOutput(); err != nil || !strings.Contains(string(out), "Trusted comment: vmchamp 1.1.0") {
			t.Errorf("minisign -V: %v\n%s", err, out)
		}
	}
}

// keyBuild builds vmchamp of version ver with the release key pub, as a
// test build: by -ldflags.
func keyBuild(root, out, ver, pub string) error {
	t0 := time.Now()
	ld := "-X github.com/wubbl0rz/VmChamp/internal/version.release=" + ver + " -X github.com/wubbl0rz/VmChamp/internal/upgrade.releaseKey=" + pub
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", ld, "-o", out, "./cmd/vmchamp")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %v\n%s", ver, err, b)
	}
	fmt.Printf("e2e: built vmchamp %s with the test key in %v\n", ver, time.Since(t0).Round(time.Second))
	return nil
}

// minisign2 says whether mini is minisign 2 (SLH-DSA), not 0.12.
func minisign2(mini string) bool {
	out, err := exec.Command(mini, "-v").Output()
	return err == nil && strings.HasPrefix(string(out), "minisign 2.")
}

// signKey is a minisign 2 (SLH-DSA) secret key.
type signKey struct {
	id [8]byte
	sk slhdsa.PrivateKey
}

// readSecretKey reads a minisign 2 secret key without a password
// (minisign -G -W): base64 of "SL", kdf "\0\0", "B2", salt (32), ops
// and mem limits (8 each), then the key ID (8), the SLH-DSA-SHA2-128s
// key (64: its secret seed and PRF key, then the public key) and a
// checksum (32).
func readSecretKey(t *testing.T, path string) signKey {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(readFile(t, path)), "\n")
	b, err := base64.StdEncoding.DecodeString(lines[len(lines)-1])
	if err != nil || len(b) != 158 || string(b[:2]) != "SL" || b[2] != 0 || b[3] != 0 {
		t.Fatalf("%s: not a minisign 2 secret key without a password (%v)", path, err)
	}
	k := signKey{sk: slhdsa.PrivateKey{ID: slhdsa.SHA2_128s}}
	copy(k.id[:], b[54:62])
	if err := k.sk.UnmarshalBinary(b[62:126]); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return k
}

func newTestKey(t *testing.T) signKey {
	_, sk, err := slhdsa.GenerateKey(rand.Reader, slhdsa.SHA2_128s)
	if err != nil {
		t.Fatal(err)
	}
	k := signKey{sk: sk}
	rand.Read(k.id[:])
	return k
}

// sign is minisign 2's signature (.minisig2) of msg with the trusted
// comment trusted: SLH-DSA-SHA2-128s, context "minisign", over SHA-256
// of msg and the comment; no global signature line.
func (k signKey) sign(t *testing.T, msg []byte, trusted string) []byte {
	t.Helper()
	h := sha256.Sum256(msg)
	sig, err := slhdsa.SignRandomized(&k.sk, rand.Reader, slhdsa.NewMessage(append(h[:], trusted...)), []byte("minisign"))
	if err != nil {
		t.Fatal(err)
	}
	line := append(append([]byte("SL"), k.id[:]...), sig...)
	return []byte("untrusted comment: signature of the e2e test\n" +
		base64.StdEncoding.EncodeToString(line) + "\ntrusted comment: " + trusted + "\n")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// dirState is what dir holds: each file's name, mode and sum.
func dirState(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, e := range es {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(p)
		h := sha256.Sum256(b)
		parts = append(parts, fmt.Sprintf("%s %v %x", e.Name(), fi.Mode(), h[:6]))
	}
	return strings.Join(parts, ", ")
}
