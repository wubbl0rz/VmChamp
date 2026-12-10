package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The X display: that of the ssh login used last (its login shell's
// DISPLAY and XAUTHORITY), else vmchamp start's; none that is no display.
func TestDesktopXDisplay(t *testing.T) {
	d := testDesktop(t, nil, map[string]string{"DISPLAY": ":0", "XAUTHORITY": "/run/user/1000/xauth"})
	if dp, xa, from, why := d.xDisplay(); dp != ":0" || xa != "/run/user/1000/xauth" || from != "vmchamp start" || why != "" {
		t.Errorf("start's: %q %q %q %q", dp, xa, from, why)
	}
	for _, bad := range []string{"", "x", ":0; rm -rf /", ":abc", "host:0\n"} {
		d := testDesktop(t, nil, map[string]string{"DISPLAY": bad})
		if dp, _, _, why := d.xDisplay(); dp != "" || why == "" {
			t.Errorf("DISPLAY %q taken: %q", bad, dp)
		}
	}
	// A relative XAUTHORITY is none (the default file).
	d = testDesktop(t, nil, map[string]string{"DISPLAY": ":1", "XAUTHORITY": "rel/x"})
	if _, xa, _, _ := d.xDisplay(); xa != "" {
		t.Errorf("relative XAUTHORITY taken: %q", xa)
	}

	a := newTestPty(t)
	d = testDesktop(t, nil, map[string]string{"DISPLAY": ":0"})
	addProc(t, d.proc, 10, 1, 10, 0, "sshd-session")
	addProc(t, d.proc, 31, 10, 31, a.ttyNr(), "zsh")
	environ := func(env string) {
		if err := os.WriteFile(filepath.Join(d.proc, "31", "environ"), []byte(env), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	environ("HOME=/h\x00DISPLAY=localhost:10.0\x00XAUTHORITY=/h/.Xauthority\x00")
	if dp, xa, from, _ := d.xDisplay(); dp != "localhost:10.0" || xa != "/h/.Xauthority" || !strings.HasPrefix(from, "ssh login") {
		t.Errorf("the login's: %q %q %q", dp, xa, from)
	}
	// A login without -Y: vmchamp start's.
	environ("HOME=/h\x00")
	if dp, _, from, _ := d.xDisplay(); dp != ":0" || from != "vmchamp start" {
		t.Errorf("login without DISPLAY: %q %q", dp, from)
	}
}

// popupDesktop is a Desktop whose popup is the shell script sh.
func popupDesktop(t *testing.T, sh string) *Desktop {
	d := testDesktop(t, nil, map[string]string{"DISPLAY": "localhost:12.0"})
	d.popupCmd = func() []string { return []string{"/bin/sh", "-c", sh} }
	return d
}

func TestDesktopPopup(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env")
	d := popupDesktop(t, `cat > `+dir+`/req; echo "$DISPLAY" > `+envFile+`; echo shown; echo '{"answer":"ok"}'`)
	done := make(chan string, 1)
	way, why := d.Popup("proj", "ci", "build done", func(r string) { done <- r })
	if way != NoticePopup || why != "" {
		t.Fatalf("%q %q", way, why)
	}
	select {
	case r := <-done:
		if r != "the user pressed ok" {
			t.Errorf("done %q", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no done")
	}
	if b, _ := os.ReadFile(envFile); strings.TrimSpace(string(b)) != "localhost:12.0" {
		t.Errorf("DISPLAY %q", b)
	}
	req, _ := os.ReadFile(dir + "/req")
	for _, want := range []string{`"machine":"proj"`, `"label":"ci"`, `"text":"build done"`, `"id":"ok"`} {
		if !strings.Contains(string(req), want) {
			t.Errorf("request %s lacks %s", req, want)
		}
	}

	// Closed without an answer.
	d = popupDesktop(t, `echo shown; echo '{"answer":"","closed":"escape"}'`)
	way, _ = d.Popup("proj", "", "x", func(r string) { done <- r })
	if r := <-done; way != NoticePopup || r != "closed without an answer (escape)" {
		t.Errorf("%q %q", way, r)
	}
}

// No window: NoticeNone and why (its error, without "vmchamp: "), no
// done; one that does not show in time is killed.
func TestDesktopPopupFails(t *testing.T) {
	d := popupDesktop(t, `echo 'vmchamp: the X display gives this program no RENDER extension' >&2; exit 1`)
	called := false
	way, why := d.Popup("proj", "", "x", func(string) { called = true })
	if way != NoticeNone || !strings.Contains(why, "localhost:12.0") || !strings.HasSuffix(why, "failed: the X display gives this program no RENDER extension") {
		t.Errorf("%q %q", way, why)
	}
	defer func(w time.Duration) { popupShowWait = w }(popupShowWait)
	popupShowWait = 200 * time.Millisecond
	d = popupDesktop(t, `exec sleep 30`)
	start := time.Now()
	way, why = d.Popup("proj", "", "x", func(string) { called = true })
	if way != NoticeNone || !strings.Contains(why, "did not show in") || time.Since(start) > 5*time.Second {
		t.Errorf("%q %q after %s", way, why, time.Since(start))
	}
	if called {
		t.Error("done called without a window")
	}
	d = testDesktop(t, nil, nil)
	if way, why := d.Popup("proj", "", "x", nil); way != NoticeNone || !strings.HasPrefix(why, "no X display") {
		t.Errorf("no display: %q %q", way, why)
	}
}

// One window per machine at a time.
func TestDesktopPopupOneAtATime(t *testing.T) {
	dir := t.TempDir()
	d := popupDesktop(t, `echo shown; while [ ! -e `+dir+`/go ]; do sleep 0.05; done; echo '{"answer":"ok"}'`)
	var wg sync.WaitGroup
	wg.Add(1)
	if way, _ := d.Popup("proj", "", "1", func(string) { wg.Done() }); way != NoticePopup {
		t.Fatalf("first: %q", way)
	}
	if way, why := d.Popup("proj", "", "2", nil); way != NoticeNone || why != "a popup of this machine is open" {
		t.Errorf("second: %q %q", way, why)
	}
	os.WriteFile(dir+"/go", nil, 0o644)
	wg.Wait()
	d.popupCmd = func() []string { return []string{"/bin/sh", "-c", `echo shown; echo '{"answer":"ok"}'`} }
	if way, _ := d.Popup("proj", "", "3", nil); way != NoticePopup {
		t.Errorf("after the first closed: %q", way)
	}
}
