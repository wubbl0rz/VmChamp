package guest

import (
	"bufio"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"golang.org/x/sys/unix"
)

// askBridge writes its request into --serve's FIFO and reads the
// answer from its own r.<pid>, as vmchamp-open does; no --serve
// listening is ErrNoBridge at once.
func TestAskBridge(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	if _, err := askBridge(bridge.NetRules, "", ""); !errors.Is(err, ErrNoBridge) {
		t.Fatalf("no dir: %v", err)
	}
	dir := filepath.Join(rt, "vmchamp")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "open")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := askBridge(bridge.NetRules, "", ""); !errors.Is(err, ErrNoBridge) || time.Since(start) > time.Second {
		t.Fatalf("no reader: %v after %s", err, time.Since(start))
	}

	// A --serve: reads the request, answers into r.<id>.
	f, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			l := sc.Text()
			lines <- l
			fs := strings.Fields(l)
			id := fs[len(fs)-1]
			ans := bridge.AnswerText(id, `{"rules":[],"big":"`+strings.Repeat("x", 100<<10/2)+`"}`)
			if strings.Contains(l, " test ") {
				ans = bridge.Answer(id, errors.New("x.org: no\x1b[31m"))
			}
			w, err := os.OpenFile(filepath.Join(dir, "r."+id), os.O_WRONLY, 0)
			if err != nil {
				continue
			}
			w.WriteString(ans)
			w.Close()
		}
	}()
	text, err := askBridge(bridge.NetRules, "", "")
	if err != nil || !strings.HasPrefix(text, `{"rules":[]`) || len(text) < 50<<10 {
		t.Fatalf("rules: %v %.40q (%d bytes)", err, text, len(text))
	}
	if l := <-lines; l != bridge.Prefix+"net rules "+strconv.Itoa(os.Getpid()) {
		t.Errorf("request %q", l)
	}
	if _, err := askBridge(bridge.NetTest, "udp", "x.org:53"); err == nil || err.Error() != "x.org: no[31m" {
		t.Errorf("an error answer: %v", err)
	}
	if l := <-lines; l != bridge.Prefix+"net test udp "+base64.StdEncoding.EncodeToString([]byte("x.org:53"))+" "+strconv.Itoa(os.Getpid()) {
		t.Errorf("request %q", l)
	}
	if _, err := os.Stat(filepath.Join(dir, "r."+strconv.Itoa(os.Getpid()))); err == nil {
		t.Errorf("r.<id> left behind")
	}
	// The request is one the bridge takes.
	for _, l := range []string{
		bridge.Prefix + "net rules 12",
		bridge.Prefix + "net test udp " + base64.StdEncoding.EncodeToString([]byte("x.org:53")) + " 12",
	} {
		if _, err := bridge.Parse(l); err != nil {
			t.Errorf("%q: %v", l, err)
		}
	}

	// A dir of another mode is no bridge's.
	os.Chmod(dir, 0o755)
	if _, err := askBridge(bridge.NetRules, "", ""); !errors.Is(err, ErrNoBridge) {
		t.Errorf("dir 0755: %v", err)
	}
}

// A bridge that takes the request and never answers: askBridge gives
// up after netWait.
func TestAskBridgeNoAnswer(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	dir := filepath.Join(rt, "vmchamp")
	os.Mkdir(dir, 0o700)
	fifo := filepath.Join(dir, "open")
	unix.Mkfifo(fifo, 0o600)
	f, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := netWait
	netWait = 200 * time.Millisecond
	defer func() { netWait = old }()
	if _, err := askBridge(bridge.NetBlocked, "", ""); err == nil || !strings.Contains(err.Error(), "the host does not answer; run vmchamp start there") {
		t.Errorf("no answer: %v", err)
	}
}
