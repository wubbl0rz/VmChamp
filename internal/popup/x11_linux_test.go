package popup

import (
	"context"
	"image"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

// The tests here need an X display with XTEST and RENDER, and no window
// manager (or one that does not move windows away): set
// VMCHAMP_POPUP_TEST_DISPLAY to it, such as an Xvfb's ":77". Without MIT-SHM
// (Xvfb -extension MIT-SHM) it is as on ssh -Y. The popup's connection
// counts the bytes it sends: a hover or a key must cost little.

// Byte budgets of what the popup sends to the display.
const (
	budgetStart  = 48 << 10 // window, glyphs, masks, the first picture
	budgetChange = 1 << 10  // a hover, a focus move
)

type countConn struct {
	net.Conn
	n *atomic.Int64
}

func (c countConn) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.Conn.Write(p)
}

// harness runs a popup of q on the test display and drives it.
type harness struct {
	t      *testing.T
	drv    *xgb.Conn
	root   xproto.Window
	win    xproto.Window
	l      layout
	sent   atomic.Int64
	result chan Result
	keys   map[xproto.Keysym]xproto.Keycode
}

func testDisplay(t *testing.T) string {
	d := os.Getenv("VMCHAMP_POPUP_TEST_DISPLAY")
	if d == "" {
		t.Skip("VMCHAMP_POPUP_TEST_DISPLAY is not set (an X display such as an Xvfb's)")
	}
	return d
}

func start(t *testing.T, q Request) *harness {
	t.Helper()
	d := testDisplay(t)
	num := strings.TrimPrefix(d, ":")
	if i := strings.IndexByte(num, '.'); i >= 0 {
		num = num[:i]
	}
	nc, err := net.Dial("unix", "/tmp/.X11-unix/X"+num)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, result: make(chan Result, 1)}
	c, err := xgb.NewConnNet(countConn{nc, &h.sent})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if h.drv, err = xgb.NewConnDisplay(d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.drv.Close)
	if err := xtest.Init(h.drv); err != nil {
		t.Fatal(err)
	}
	setup := xproto.Setup(h.drv)
	h.root = setup.DefaultScreen(h.drv).Root
	km, err := xproto.GetKeyboardMapping(h.drv, setup.MinKeycode, byte(setup.MaxKeycode-setup.MinKeycode+1)).Reply()
	if err != nil {
		t.Fatal(err)
	}
	h.keys = map[xproto.Keysym]xproto.Keycode{}
	for i, ks := range km.Keysyms {
		if i%int(km.KeysymsPerKeycode) == 0 {
			if _, ok := h.keys[ks]; !ok {
				h.keys[ks] = setup.MinKeycode + xproto.Keycode(i/int(km.KeysymsPerKeycode))
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ready := make(chan struct{})
	go func() {
		r, err := show(ctx, c, q, func(w xproto.Window, l layout) {
			h.win, h.l = w, l
			close(ready)
		})
		if err != nil {
			t.Errorf("show: %v", err)
		}
		h.result <- r
	}()
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("no window in 10 s")
	}
	h.settle()
	t.Logf("start: %d bytes", h.sent.Load())
	if n := h.sent.Load(); n > budgetStart {
		t.Errorf("start sent %d bytes, budget %d", n, budgetStart)
	}
	return h
}

// settle waits until the popup has sent what it will.
func (h *harness) settle() {
	time.Sleep(300 * time.Millisecond)
}

// change does f and checks what the popup sent for it.
func (h *harness) change(what string, f func()) {
	h.t.Helper()
	before := h.sent.Load()
	f()
	h.settle()
	n := h.sent.Load() - before
	h.t.Logf("%s: %d bytes", what, n)
	if n > budgetChange {
		h.t.Errorf("%s sent %d bytes, budget %d", what, n, budgetChange)
	}
	if n == 0 {
		h.t.Errorf("%s sent nothing: no redraw?", what)
	}
}

func (h *harness) centre(i int) image.Point {
	r := h.l.Buttons[i]
	tr, err := xproto.TranslateCoordinates(h.drv, h.win, h.root, int16((r.Min.X+r.Max.X)/2), int16((r.Min.Y+r.Max.Y)/2)).Reply()
	if err != nil {
		h.t.Fatal(err)
	}
	return image.Pt(int(tr.DstX), int(tr.DstY))
}

func (h *harness) move(p image.Point) {
	xtest.FakeInput(h.drv, xproto.MotionNotify, 0, 0, h.root, int16(p.X), int16(p.Y), 0)
	h.drv.Sync()
}

func (h *harness) click() {
	xtest.FakeInput(h.drv, xproto.ButtonPress, 1, 0, h.root, 0, 0, 0)
	xtest.FakeInput(h.drv, xproto.ButtonRelease, 1, 0, h.root, 0, 0, 0)
	h.drv.Sync()
}

func (h *harness) key(ks xproto.Keysym) {
	h.t.Helper()
	kc, ok := h.keys[ks]
	if !ok {
		h.t.Fatalf("no key for keysym %#x", ks)
	}
	// The window must have the keyboard: there is no window manager to
	// give it.
	xproto.SetInputFocus(h.drv, xproto.InputFocusPointerRoot, h.win, xproto.TimeCurrentTime)
	xtest.FakeInput(h.drv, xproto.KeyPress, byte(kc), 0, h.root, 0, 0, 0)
	xtest.FakeInput(h.drv, xproto.KeyRelease, byte(kc), 0, h.root, 0, 0, 0)
	h.drv.Sync()
}

// typeKeys types s (a-z, A-Z, digits, space) on the keyboard, Shift for
// capitals.
func (h *harness) typeKeys(s string) {
	h.t.Helper()
	for _, r := range s {
		ks, shift := xproto.Keysym(r), false
		if r >= 'A' && r <= 'Z' {
			ks, shift = xproto.Keysym(r-'A'+'a'), true
		}
		if shift {
			h.press(0xffe1, xproto.KeyPress)
		}
		h.key(ks)
		if shift {
			h.press(0xffe1, xproto.KeyRelease)
		}
	}
}

func (h *harness) press(ks xproto.Keysym, typ byte) {
	h.t.Helper()
	kc, ok := h.keys[ks]
	if !ok {
		h.t.Fatalf("no key for keysym %#x", ks)
	}
	xtest.FakeInput(h.drv, typ, byte(kc), 0, h.root, 0, 0, 0)
	h.drv.Sync()
}

func (h *harness) want(r Result) {
	h.t.Helper()
	select {
	case got := <-h.result:
		if got != r {
			h.t.Errorf("result %+v, want %+v", got, r)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatalf("no result in 5 s, want %+v", r)
	}
}

func (h *harness) none() {
	h.t.Helper()
	select {
	case got := <-h.result:
		h.t.Fatalf("result %+v too early", got)
	default:
	}
}

var testReq = Request{
	Machine: "myapp", Label: "gh-token",
	Text:    "The machine asks for gh-token.\nIt wants it for gh pr create.",
	Buttons: []Button{{"once", "Allow once"}, {"10m", "Allow 10 min"}, {"deny", "Deny"}},
	Focus:   "deny",
}

func TestShowClick(t *testing.T) {
	h := start(t, testReq)
	time.Sleep(readyDelay)
	h.change("hover", func() { h.move(h.centre(1)) })
	h.change("hover to another button", func() { h.move(h.centre(0)) })
	h.none()
	h.click()
	h.want(Result{Answer: "once"})
}

func TestShowKeys(t *testing.T) {
	h := start(t, testReq)
	time.Sleep(readyDelay)
	h.change("tab", func() { h.key(ksTab) })
	h.none()
	// Focus "deny" + tab: the first, "once".
	h.key(ksReturn)
	h.want(Result{Answer: "once"})
}

func TestShowEscape(t *testing.T) {
	h := start(t, testReq)
	time.Sleep(readyDelay)
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

// A key typed just as the window shows (meant for another window) does
// not answer.
func TestShowTooEarly(t *testing.T) {
	h := start(t, testReq)
	h.key(ksReturn)
	h.move(h.centre(0))
	h.click()
	h.settle()
	h.none()
	time.Sleep(readyDelay)
	h.key(ksReturn)
	h.want(Result{Answer: "deny"})
}

func TestShowTimeout(t *testing.T) {
	q := testReq
	q.TimeoutSec = 1
	h := start(t, q)
	h.want(Result{Closed: ClosedTimeout})
}

// A machine's text with many unknown and blank runes costs no more.
func TestShowOddText(t *testing.T) {
	q := testReq
	q.Text = strings.Repeat("日本語 ✓ ‮​", 60) + "\n" + strings.Repeat("ok ", 200)
	h := start(t, q)
	time.Sleep(readyDelay)
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

var inputReq = Request{
	Machine: "myapp", Label: "gh-token",
	Text:    "The machine asks for a token.",
	Buttons: []Button{{"ok", "OK"}, {"cancel", "Cancel"}},
	Input:   &Input{Placeholder: "the token"},
}

// The field has the keyboard first: typing (Shift, space), the cursor,
// deleting, each for little; Enter is the request's focus button with
// what was typed.
func TestShowInput(t *testing.T) {
	h := start(t, inputReq)
	time.Sleep(readyDelay)
	h.change("a key", func() { h.typeKeys("a") })
	h.change("a capital", func() { h.typeKeys("B") })
	h.typeKeys("x cd")
	h.change("left", func() { h.key(ksLeft) })
	h.change("backspace", func() { h.key(ksBackSpace) })
	h.key(ksEnd)
	h.none()
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "aBx d"})
}

// Hidden: dots for the runes, what was typed in the Result; Tab goes on
// to the buttons, Escape gives no text.
func TestShowInputHidden(t *testing.T) {
	q := inputReq
	q.Input = &Input{Hidden: true}
	h := start(t, q)
	time.Sleep(readyDelay)
	h.change("a hidden key", func() { h.typeKeys("s") })
	h.typeKeys("3cret")
	h.key(ksTab)
	h.key(ksTab)
	h.key(ksReturn)
	h.want(Result{Answer: "cancel", Text: "s3cret"})

	h = start(t, q)
	time.Sleep(readyDelay)
	h.typeKeys("abc")
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

// Keys typed just as the window shows stay out of the field.
func TestShowInputTooEarly(t *testing.T) {
	h := start(t, inputReq)
	h.typeKeys("early")
	time.Sleep(readyDelay)
	h.typeKeys("late")
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "late"})
}
