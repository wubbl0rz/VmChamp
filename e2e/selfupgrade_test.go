//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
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

	"github.com/wubbl0rz/VmChamp/internal/minisign"
)

// TestSelfUpgrade: self upgrade against a local fake release signed with
// the test key (internal/upgrade/testdata/test.key, minisign 2 SLH-DSA),
// compiled into test builds via -ldflags. A newer release installs; a
// changed binary, one missing from the sums, an older release, a package
// manager's binary and an unwritable dir are refused, leaving the dir as
// it was; --check changes nothing. Signature cases: internal/upgrade's tests.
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

	// install puts the installed vmchamp back in binDir before each case.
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
	// refused: the run fails naming words and binDir is unchanged
	// (wording: internal/upgrade's tests).
	refused := func(t *testing.T, bin string, words []string, args ...string) {
		before := dirState(t, filepath.Dir(bin))
		out, code := run(bin, args...)
		if code != 1 || !hasTag(out, "error") || !hasWords(out, words...) {
			t.Errorf("exit %d, want a refusal (exit 1, error:) naming %q:\n%s", code, words, out)
		}
		if after := dirState(t, filepath.Dir(bin)); after != before {
			t.Errorf("the directory changed:\nbefore %s\nafter  %s", before, after)
		}
	}

	// Signature tampering, other keys, Ed25519 and comments are covered
	// by internal/upgrade's unit tests; here what self upgrade does around them.
	t.Run("changed binary", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		mu.Lock()
		files[asset] = append([]byte(newData), 0)
		mu.Unlock()
		refused(t, bin, []string{"does not match the signed checksum"})
	})
	t.Run("binary not in the sums", func(t *testing.T) {
		bin := install(binDir)
		sums := sumsOf(map[string]string{"vmchamp-other-arch": "x"})
		serve(sums, key.sign(t, sums, "vmchamp 1.1.0"), []byte(newData))
		refused(t, bin, []string{"1.1.0", "has no build for"})
	})
	t.Run("older release", func(t *testing.T) {
		bin := install(binDir)
		release("0.9.0", newData)
		refused(t, bin, []string{"0.9.0", "1.0.0"})
	})
	t.Run("same version", func(t *testing.T) {
		bin := install(binDir)
		release("1.0.0", oldData)
		before := dirState(t, binDir)
		out, code := run(bin)
		if code != 0 || !hasWords(out, "1.0.0") {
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
		refused(t, bin, []string{bin, "brew"})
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
		refused(t, bin, []string{binDir})
	})
	t.Run("check", func(t *testing.T) {
		bin := install(binDir)
		release("1.1.0", newData)
		before := dirState(t, binDir)
		out, code := run(bin, "--check")
		if code != 0 || !hasWords(out, "1.1.0") {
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
		if code != 0 || !hasWords(out, "1.1.0") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		es, _ := os.ReadDir(binDir)
		fi, err := os.Stat(bin)
		if len(es) != 1 || err != nil || fi.Mode().Perm() != 0o751 || readFile(t, bin) != newData {
			t.Errorf("after: %d files, mode %v, %v, the release's binary: %v", len(es), fi.Mode(), err, readFile(t, bin) == newData)
		}
		// The new one runs and, being newest, changes nothing.
		if v, err := exec.Command(bin, "--version").Output(); err != nil || strings.TrimSpace(string(v)) != "vmchamp 1.1.0" {
			t.Errorf("the new binary's --version: %q (%v)", v, err)
		}
		before := dirState(t, binDir)
		out, code = run(bin)
		if code != 0 || dirState(t, binDir) != before {
			t.Errorf("the new binary: exit %d, the directory changed: %v:\n%s", code, dirState(t, binDir) != before, out)
		}
	})
	t.Run("from a development build", func(t *testing.T) {
		bin := install(binDir)
		if err := os.WriteFile(bin, []byte(readFile(t, devBin)), 0o755); err != nil {
			t.Fatal(err)
		}
		release("1.1.0", newData)
		before := dirState(t, binDir)
		out, code := run(bin, "--check")
		if code != 0 || !hasWords(out, "1.1.0", "dev") || dirState(t, binDir) != before {
			t.Errorf("--check: exit %d, the directory changed: %v:\n%s", code, dirState(t, binDir) != before, out)
		}
		out, code = run(bin)
		if code != 0 || readFile(t, bin) != newData {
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
		if out, code := run(link); code != 0 || !strings.Contains(out, bin) {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if target, err := os.Readlink(link); err != nil || target != bin || readFile(t, bin) != newData {
			t.Errorf("the link is %q (%v), the target the release's: %v", target, err, readFile(t, bin) == newData)
		}
	})
}

// keyBuild builds vmchamp version ver with release key pub via -ldflags.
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

// signKey is the test's minisign 2 key (internal/minisign signs as
// minisign 2 does).
type signKey struct{ k minisign.SecretKey }

// readSecretKey reads an unencrypted minisign 2 secret key (minisign -G -W).
func readSecretKey(t *testing.T, path string) signKey {
	t.Helper()
	k, err := minisign.ParseSecretKey([]byte(readFile(t, path)))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return signKey{k}
}

// sign makes a .minisig2 of msg with the trusted comment.
func (k signKey) sign(t *testing.T, msg []byte, trusted string) []byte {
	t.Helper()
	sig, err := k.k.Sign(msg, trusted)
	if err != nil {
		t.Fatal(err)
	}
	return sig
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
