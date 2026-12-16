package tools

// Helpers of the release tools' tests: files, scripts running in
// the background, and the throwaway release key with a minisig built
// for it (as the release's repotools image has one built for the real
// key). Signatures are made in Go (internal/minisign): no minisign
// binary is needed or used.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/minisign"
)

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func mustFail(t *testing.T, out string, err error, want ...string) {
	t.Helper()
	t.Logf("%v\n%s", err, out)
	if err == nil {
		t.Fatalf("it went through:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Errorf("%s is still there", path)
	}
}

func there(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s is not there: %v", path, err)
	}
}

// syncBuf: a script's output while it runs.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// started: a script running in the background.
type started struct {
	cmd  *exec.Cmd
	out  *syncBuf
	done chan error
}

func startCmd(t *testing.T, cmd *exec.Cmd) *started {
	t.Helper()
	r := &started{cmd: cmd, out: &syncBuf{}, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = r.out, r.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { r.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		r.done <- <-r.done
	})
	return r
}

// waitFor: until the output has want (or the script ended).
func (r *started) waitFor(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if strings.Contains(r.out.String(), want) {
			return
		}
		select {
		case err := <-r.done:
			r.done <- err
			t.Fatalf("it ended (%v) before %q:\n%s", err, want, r.out)
		default:
		}
	}
	t.Fatalf("no %q after 60 s:\n%s", want, r.out)
}

func (r *started) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(90 * time.Second):
		t.Fatalf("still runs after 90 s:\n%s", r.out)
		return nil
	}
}

// testRelease: a throwaway release key and a minisig whose compiled-in
// release key it is, made once per test run.
type testReleaseKey struct {
	key     minisign.SecretKey
	pubLine string
	minisig string // the binary
}

var (
	relKeyOnce sync.Once
	relKey     testReleaseKey
	relKeyErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if relKey.minisig != "" && filepath.Base(relKey.minisig) == "minisig" {
		_ = os.RemoveAll(filepath.Dir(relKey.minisig))
	}
	os.Exit(code)
}

func releaseKey(t *testing.T) testReleaseKey {
	t.Helper()
	relKeyOnce.Do(func() {
		k, err := minisign.Generate()
		if err != nil {
			relKeyErr = err
			return
		}
		line, err := k.PublicLine()
		if err != nil {
			relKeyErr = err
			return
		}
		d, err := os.MkdirTemp("", "minisig-test-")
		if err != nil {
			relKeyErr = err
			return
		}
		bin := filepath.Join(d, "minisig")
		cmd := exec.Command("go", "build", "-o", bin, "-ldflags",
			"-X github.com/wubbl0rz/VmChamp/internal/upgrade.releaseKey="+line, "./minisig")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			relKeyErr = err
			relKey.minisig = string(out)
			return
		}
		relKey = testReleaseKey{key: k, pubLine: line, minisig: bin}
	})
	if relKeyErr != nil {
		t.Fatalf("the test release key or its minisig: %v\n%s", relKeyErr, relKey.minisig)
	}
	return relKey
}

// releaseKeyOther: another key, not the release key.
func releaseKeyOther(t *testing.T) minisign.SecretKey {
	t.Helper()
	k, err := minisign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sign writes file.minisig2 (or to) with key and the trusted comment.
func sign(t *testing.T, key minisign.SecretKey, file, comment, to string) {
	t.Helper()
	msg, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := key.Sign(msg, comment)
	if err != nil {
		t.Fatal(err)
	}
	if to == "" {
		to = file + ".minisig2"
	}
	write(t, to, string(sig), 0o644)
}

// pasteBlock: the block for your machine printed after the first line
// that holds head: the lines indented by 4 spaces after it (one blank
// line between), the indent taken off. A block is "( set -e" … ")",
// nothing else on its lines, followed by a blank line.
func pasteBlock(t *testing.T, out, head string) string {
	t.Helper()
	i := strings.Index(out, head)
	if i < 0 {
		t.Fatalf("no %q in:\n%s", head, out)
	}
	lines := strings.Split(out[i+len(head):], "\n")[1:]
	if len(lines) == 0 || lines[0] != "" {
		t.Fatalf("no blank line after %q:\n%s", head, out[i:])
	}
	var b []string
	for _, l := range lines[1:] {
		if !strings.HasPrefix(l, "    ") {
			if l != "" {
				t.Errorf("no blank line after the block of %q: %q", head, l)
			}
			break
		}
		if strings.TrimRight(l, " ") != l {
			t.Errorf("a space at the end of %q", l)
		}
		b = append(b, l[4:])
	}
	if len(b) < 3 || b[0] != "( set -e" || b[len(b)-1] != ")" {
		t.Fatalf("no ( set -e … ) block after %q:\n%s", head, strings.Join(b, "\n"))
	}
	return strings.Join(b, "\n")
}
