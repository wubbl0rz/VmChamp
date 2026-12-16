package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOsascript is a Desktop whose osascript is the shell script sh.
func fakeOsascript(t *testing.T, sh string) *Desktop {
	t.Helper()
	p := filepath.Join(t.TempDir(), "osascript")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+sh+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &Desktop{osascript: p}
}

func TestDarwinNotice(t *testing.T) {
	out := filepath.Join(t.TempDir(), "args")
	d := fakeOsascript(t, `printf '%s\n' "$@" > `+out)
	if way, why := d.Notice("vmchamp · m", "done"); way != NoticeDBus || why != "" {
		t.Fatalf("way %q why %q", way, why)
	}
	b, _ := os.ReadFile(out)
	want := strings.Join(osascriptArgs(noticeScript, "vmchamp · m", "done"), "\n") + "\n"
	if string(b) != want {
		t.Errorf("osascript got\n%s\nwant\n%s", b, want)
	}
	end, way, _ := d.Question("q", "allow with:\nvmchamp-confirm a b")
	if way != NoticeDBus || end == nil {
		t.Errorf("question: way %q end %v", way, end != nil)
	}
}

func TestDarwinNoticeFails(t *testing.T) {
	d := fakeOsascript(t, "echo 'execution error: nope' >&2; exit 1")
	way, why := d.Notice("t", "b")
	if way != NoticeNone || !strings.Contains(why, "nope") {
		t.Errorf("way %q why %q", way, why)
	}
	end, way, why := d.Question("t", "b")
	if way != NoticeNone || why == "" || end == nil {
		t.Errorf("question: way %q why %q", way, why)
	}
}

// An osascript that hangs (a prompt on the screen) must not hang the
// bridge.
func TestDarwinNoticeTimeout(t *testing.T) {
	defer func(w time.Duration) { noticeWait = w }(noticeWait)
	noticeWait = 300 * time.Millisecond
	d := fakeOsascript(t, "sleep 30")
	start := time.Now()
	way, why := d.Notice("t", "b")
	if way != NoticeNone || !strings.Contains(why, "did not end") {
		t.Errorf("way %q why %q", way, why)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %s", took)
	}
}

// No buttons on macOS: NoticeNone, so the server shows a notice instead.
func TestDarwinPopup(t *testing.T) {
	d := fakeOsascript(t, "exit 0")
	called := false
	way, why := d.Popup("m", "", "b", func(string) { called = true })
	if way != NoticeNone || why == "" || called {
		t.Errorf("way %q why %q done called %v", way, why, called)
	}
}

// Security: the real osascript gets hostile text as argv and hands it
// back unchanged: it never became script. (Echoes instead of showing, so
// no notice per test run.)
func TestDarwinOsascriptHostile(t *testing.T) {
	d := NewDesktop()
	if _, err := os.Stat(d.osascript); err != nil {
		t.Skip("no osascript:", err)
	}
	echo := []string{"on run argv", `return (item 1 of argv) & "|" & (item 2 of argv)`, "end run"}
	for _, h := range hostileTexts {
		got, err := d.output(echo, h, h)
		if want := h + "|" + h + "\n"; err != nil || got != want {
			t.Errorf("text %q: got %q %v, want %q", h, got, err, want)
		}
	}
}

// TestDarwinRealNotice shows one real notice with VMCHAMP_TEST_MAC_NOTICE
// set (to look at the screen).
func TestDarwinRealNotice(t *testing.T) {
	if os.Getenv("VMCHAMP_TEST_MAC_NOTICE") == "" {
		t.Skip("VMCHAMP_TEST_MAC_NOTICE not set")
	}
	way, why := NewDesktop().Notice(MachineNoticeTitle("macstage2", "test"), NoticeText("vmchamp notice test \" \\ ' from macstage2"))
	t.Logf("way %q why %q", way, why)
	if way != NoticeDBus {
		t.Fail()
	}
}
