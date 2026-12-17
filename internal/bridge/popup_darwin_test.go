package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// popupDone collects what Popup hands done.
func popupDone() (func(string), func(t *testing.T) string) {
	ch := make(chan string, 1)
	return func(r string) { ch <- r }, func(t *testing.T) string {
		t.Helper()
		select {
		case r := <-ch:
			return r
		case <-time.After(10 * time.Second):
			t.Fatal("done never called")
		}
		return ""
	}
}

// The dialog gets the title, text and timeout as argv (never in the
// script); a quick answer is NoticePopup and done hears it.
func TestDarwinPopupAnswer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "args")
	d := fakeOsascript(t, `printf '%s\n' "$@" > `+out+`; echo button:OK`)
	done, wait := popupDone()
	if way, why := d.Popup("m", "build", "done \"x\"", done); way != NoticePopup || why != "" {
		t.Fatalf("way %q why %q", way, why)
	}
	if r := wait(t); r != "the user pressed ok" {
		t.Errorf("result %q", r)
	}
	b, _ := os.ReadFile(out)
	want := strings.Join(osascriptArgs(popupScript, "vmchamp · m · build", "done \"x\"", "300"), "\n") + "\n"
	if string(b) != want {
		t.Errorf("osascript got\n%s\nwant\n%s", b, want)
	}
}

// A dialog still up after popupShowWait is shown; one at a time; done
// hears the end later.
func TestDarwinPopupOpen(t *testing.T) {
	defer func(w time.Duration) { popupShowWait = w }(popupShowWait)
	popupShowWait = 100 * time.Millisecond
	gate := filepath.Join(t.TempDir(), "gate")
	d := fakeOsascript(t, `while [ ! -e `+gate+` ]; do sleep 0.05; done; echo "gave up"`)
	done, wait := popupDone()
	if way, _ := d.Popup("m", "", "b", done); way != NoticePopup {
		t.Fatalf("way %q", way)
	}
	if way, why := d.Popup("m", "", "b2", nil); way != NoticeNone || !strings.Contains(why, "open") {
		t.Errorf("second popup: way %q why %q", way, why)
	}
	os.WriteFile(gate, nil, 0o600)
	if r := wait(t); r != "closed without an answer (timeout)" {
		t.Errorf("result %q", r)
	}
	if way, _ := d.Popup("m", "", "b3", nil); way != NoticePopup {
		t.Errorf("after the end: way %q", way)
	}
}

// An osascript that fails at once (no GUI session) is NoticeNone with
// why, so the server shows a notice; done is not called.
func TestDarwinPopupFails(t *testing.T) {
	d := fakeOsascript(t, "echo 'execution error: No user interaction allowed. (-1713)' >&2; exit 1")
	called := false
	way, why := d.Popup("m", "", "b", func(string) { called = true })
	if way != NoticeNone || !strings.Contains(why, "-1713") || called {
		t.Errorf("way %q why %q done %v", way, why, called)
	}
	if way, _ := d.Popup("m", "", "b", nil); way != NoticeNone {
		t.Errorf("again: way %q", way)
	}
}

func TestDialogResult(t *testing.T) {
	fail := errors.New("exit status 1")
	for _, c := range []struct {
		out, errOut string
		err         error
		want        string
	}{
		{"button:OK\n", "", nil, "the user pressed ok"},
		{"gave up\n", "", nil, "closed without an answer (timeout)"},
		{"", "execution error: User canceled. (-128)", fail, "closed without an answer (escape)"},
		{"", "execution error: nope\x1b[31m", fail, "osascript failed: execution error: nope[31m"},
		{"", "", fail, "osascript failed: exit status 1"},
		{"what", "", nil, `osascript answered "what"`},
	} {
		if got := dialogResult(c.out, c.errOut, c.err); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.out, c.errOut, got, c.want)
		}
	}
}

// TestDarwinRealPopup shows one real dialog that gives up after 3 s,
// with VMCHAMP_TEST_MAC_POPUP set (in the logged-in user's session).
func TestDarwinRealPopup(t *testing.T) {
	if os.Getenv("VMCHAMP_TEST_MAC_POPUP") == "" {
		t.Skip("VMCHAMP_TEST_MAC_POPUP not set")
	}
	defer func(w time.Duration) { popupTimeout = w }(popupTimeout)
	popupTimeout = 3 * time.Second
	done, wait := popupDone()
	way, why := NewDesktop().Popup("macsmall", "test", NoticeText("vmchamp popup test \" \\ ' from macsmall"), done)
	t.Logf("way %q why %q", way, why)
	if way != NoticePopup {
		t.FailNow()
	}
	r := wait(t)
	t.Logf("result %q", r)
	if r != "closed without an answer (timeout)" {
		t.Fail()
	}
}
