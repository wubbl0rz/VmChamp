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
	"github.com/jezek/xgb/render"
	"github.com/jezek/xgb/xfixes"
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

// chord presses key ks with modifier key mod held (such as Shift_L
// 0xffe1, Control_L 0xffe3).
func (h *harness) chord(mod, ks xproto.Keysym) {
	h.t.Helper()
	h.press(mod, xproto.KeyPress)
	h.key(ks)
	h.press(mod, xproto.KeyRelease)
}

const (
	ksShiftL = 0xffe1
	ksCtrlL  = 0xffe3
)

// fieldPt is the root point of the field's rune boundary x pixels from
// the start of its text.
func (h *harness) fieldPt(x int) image.Point {
	t := h.l.Typed
	tr, err := xproto.TranslateCoordinates(h.drv, h.win, h.root, int16(t.X+x), int16(t.Y-2)).Reply()
	if err != nil {
		h.t.Fatal(err)
	}
	return image.Pt(int(tr.DstX), int(tr.DstY))
}

func (h *harness) button(typ byte) {
	xtest.FakeInput(h.drv, typ, 1, 0, h.root, 0, 0, 0)
	h.drv.Sync()
}

func (h *harness) atom(name string) xproto.Atom {
	r, err := xproto.InternAtom(h.drv, false, uint16(len(name)), name).Reply()
	if err != nil {
		h.t.Fatal(err)
	}
	return r.Atom
}

// clipboard makes the driver another program on the display: it owns
// the CLIPBOARD with text (UTF8_STRING) and can ask for the
// clipboard's text (read).
type clipboard struct {
	h      *harness
	win    xproto.Window
	text   string
	notify chan xproto.SelectionNotifyEvent
}

func (h *harness) clipboard(text string) *clipboard {
	h.t.Helper()
	s := xproto.Setup(h.drv).DefaultScreen(h.drv)
	win, _ := xproto.NewWindowId(h.drv)
	xproto.CreateWindow(h.drv, s.RootDepth, win, s.Root, 0, 0, 1, 1, 0, xproto.WindowClassInputOutput, s.RootVisual, 0, nil)
	cb := &clipboard{h: h, win: win, text: text, notify: make(chan xproto.SelectionNotifyEvent, 1)}
	utf8 := h.atom("UTF8_STRING")
	go func() {
		for {
			ev, err := h.drv.WaitForEvent()
			if ev == nil && err == nil {
				return
			}
			switch e := ev.(type) {
			case xproto.SelectionRequestEvent:
				p := xproto.Atom(xproto.AtomNone)
				if e.Target == utf8 {
					p = e.Property
					xproto.ChangeProperty(h.drv, xproto.PropModeReplace, e.Requestor, p, utf8, 8, uint32(len(cb.text)), []byte(cb.text))
				}
				n := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: p}
				xproto.SendEvent(h.drv, false, e.Requestor, 0, string(n.Bytes()))
				h.drv.Sync()
			case xproto.SelectionNotifyEvent:
				cb.notify <- e
			}
		}
	}()
	xproto.SetSelectionOwner(h.drv, win, h.atom("CLIPBOARD"), xproto.TimeCurrentTime)
	h.drv.Sync()
	return cb
}

// read is the clipboard's text as UTF8_STRING; "" if its owner gives
// none.
func (cb *clipboard) read() string {
	h := cb.h
	h.t.Helper()
	xproto.ConvertSelection(h.drv, cb.win, h.atom("CLIPBOARD"), h.atom("UTF8_STRING"), h.atom("TEST_CLIP"), xproto.TimeCurrentTime)
	h.drv.Sync()
	select {
	case e := <-cb.notify:
		if e.Property == xproto.AtomNone {
			return ""
		}
		r, err := xproto.GetProperty(h.drv, true, cb.win, e.Property, xproto.GetPropertyTypeAny, 0, 1<<16).Reply()
		if err != nil {
			h.t.Fatal(err)
		}
		return string(r.Value)
	case <-time.After(5 * time.Second):
		h.t.Fatal("no answer from the clipboard's owner")
	}
	return ""
}

func (h *harness) owner() xproto.Window {
	r, err := xproto.GetSelectionOwner(h.drv, h.atom("CLIPBOARD")).Reply()
	if err != nil {
		h.t.Fatal(err)
	}
	return r.Owner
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

// The field has the text cursor: a window of its own over it (the
// display shows the cursor; motion costs nothing).
func TestShowInputCursor(t *testing.T) {
	h := start(t, inputReq)
	tr, err := xproto.QueryTree(h.drv, h.win).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Children) != 1 {
		t.Fatalf("%d windows in the popup, want 1 over the field", len(tr.Children))
	}
	g, err := xproto.GetGeometry(h.drv, xproto.Drawable(tr.Children[0])).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if got := image.Rect(int(g.X), int(g.Y), int(g.X)+int(g.Width), int(g.Y)+int(g.Height)); got != h.l.Field {
		t.Errorf("the window over the field is at %v, the field at %v", got, h.l.Field)
	}
	before := h.sent.Load()
	h.move(h.fieldPt(5))
	h.move(h.fieldPt(20))
	h.settle()
	if n := h.sent.Load() - before; n != 0 {
		t.Errorf("moving over the field sent %d bytes", n)
	}
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

// The cursor over the field is the theme's text cursor, else the own
// I-beam (no theme): what the display shows (XFixes).
func TestShowInputCursorImage(t *testing.T) {
	t.Setenv("XCURSOR_THEME", "")
	t.Setenv("XCURSOR_SIZE", "")
	t.Setenv("XCURSOR_PATH", t.TempDir())
	h := start(t, inputReq)
	if err := xfixes.Init(h.drv); err != nil {
		t.Skipf("no XFixes: %v", err)
	}
	xfixes.QueryVersion(h.drv, 4, 0).Reply()
	shown := func() *xfixes.GetCursorImageReply {
		h.move(h.fieldPt(5))
		h.settle()
		r, err := xfixes.GetCursorImage(h.drv).Reply()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	want := ibeam(24, 0x000000, 0xffffff)
	if r := shown(); int(r.Width) != want.W || int(r.Xhot) != want.XHot || r.CursorImage[want.YHot*want.W+want.XHot] != 0xff000000 {
		t.Errorf("not the own I-beam: %dx%d hot %d,%d", r.Width, r.Height, r.Xhot, r.Yhot)
	}
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})

	// A theme with a text cursor of 32: that one.
	dir := t.TempDir()
	os.MkdirAll(dir+"/mine/cursors", 0o755)
	os.WriteFile(dir+"/mine/cursors/text", xcursorFile(32), 0o644)
	t.Setenv("XCURSOR_PATH", dir)
	t.Setenv("XCURSOR_THEME", "mine")
	h = start(t, inputReq)
	xfixes.Init(h.drv)
	xfixes.QueryVersion(h.drv, 4, 0).Reply()
	if r := shown(); r.Width != 32 || r.Xhot != 1 || r.Yhot != 2 {
		t.Errorf("not the theme's: %dx%d hot %d,%d", r.Width, r.Height, r.Xhot, r.Yhot)
	}
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

// Without a theme the own I-beam takes the colours of the cursor shown
// at the start: a white cursor with a black rim on the desktop (the
// root window) gives a white I-beam.
func TestShowInputCursorColours(t *testing.T) {
	t.Setenv("XCURSOR_THEME", "")
	t.Setenv("XCURSOR_SIZE", "")
	t.Setenv("XCURSOR_PATH", t.TempDir())
	d, err := xgb.NewConnDisplay(testDisplay(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := render.Init(d); err != nil {
		t.Fatal(err)
	}
	if err := xtest.Init(d); err != nil {
		t.Fatal(err)
	}
	root := xproto.Setup(d).DefaultScreen(d).Root
	formats, err := render.QueryPictFormats(d).Reply()
	if err != nil {
		t.Fatal(err)
	}
	w := &window{c: d, win: root}
	for _, f := range formats.Formats {
		if f.Depth == 32 && f.Type == render.PictTypeDirect && f.Direct.AlphaMask == 0xff && f.Direct.AlphaShift == 24 && f.Direct.RedShift == 16 {
			w.argb = f.Id
		}
	}
	white, ok := w.argbCursor(xproto.Setup(d), square(1, 0xffffff, 0x000000))
	if !ok {
		t.Skip("no ARGB cursors")
	}
	xproto.ChangeWindowAttributes(d, root, xproto.CwCursor, []uint32{uint32(white)})
	defer func() {
		xproto.ChangeWindowAttributes(d, root, xproto.CwCursor, []uint32{0})
		d.Sync()
	}()
	xtest.FakeInput(d, xproto.MotionNotify, 0, 0, root, 1, 1, 0)
	d.Sync()

	h := start(t, inputReq)
	if err := xfixes.Init(h.drv); err != nil {
		t.Skipf("no XFixes: %v", err)
	}
	xfixes.QueryVersion(h.drv, 4, 0).Reply()
	h.move(h.fieldPt(5))
	h.settle()
	r, err := xfixes.GetCursorImage(h.drv).Reply()
	if err != nil {
		t.Fatal(err)
	}
	want := ibeam(24, 0xffffff, 0x000000)
	if int(r.Width) != want.W || r.CursorImage[want.YHot*want.W+want.XHot] != 0xffffffff {
		t.Errorf("not a white I-beam: %dx%d, middle %#x", r.Width, r.Height, r.CursorImage[int(r.Yhot)*int(r.Width)+int(r.Xhot)])
	}
	h.key(ksEscape)
	h.want(Result{Closed: ClosedEscape})
}

// Shift+Home and Shift+Left select, typing and Backspace replace the
// selection, Ctrl+A selects all.
func TestShowInputSelect(t *testing.T) {
	h := start(t, inputReq)
	time.Sleep(readyDelay)
	h.typeKeys("hello world")
	h.change("Shift+Home", func() { h.chord(ksShiftL, ksHome) })
	h.typeKeys("X yz")
	h.key(ksLeft)
	h.chord(ksShiftL, ksLeft)
	h.key(ksBackSpace)
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "X z"})

	h = start(t, inputReq)
	time.Sleep(readyDelay)
	h.typeKeys("abc")
	h.chord(ksCtrlL, 'a')
	h.key(ksDelete)
	h.typeKeys("ok")
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "ok"})
}

// Dragging with the mouse selects; a double click selects a word.
func TestShowInputMouse(t *testing.T) {
	h := start(t, inputReq)
	time.Sleep(readyDelay)
	h.typeKeys("abc def")
	f := h.l.Typed.Face
	h.move(h.fieldPt(1))
	h.button(xproto.ButtonPress)
	h.change("a drag", func() { h.move(h.fieldPt(measure(f, "abc"))) })
	h.button(xproto.ButtonRelease)
	h.typeKeys("Z")
	time.Sleep(500 * time.Millisecond)
	h.move(h.fieldPt(measure(f, "Z d")))
	h.click()
	h.click()
	h.typeKeys("Q")
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "Z Q"})
}

// Ctrl+V pastes another program's clipboard (one line), Ctrl+C puts the
// selection on it; a hidden field gives nothing to the clipboard.
func TestShowInputClipboard(t *testing.T) {
	h := start(t, inputReq)
	time.Sleep(readyDelay)
	cb := h.clipboard("ghp_pasted\n")
	h.typeKeys("x")
	h.chord(ksCtrlL, 'v')
	h.settle()
	h.chord(ksCtrlL, 'a')
	h.chord(ksCtrlL, 'c')
	h.settle()
	if o := h.owner(); o != h.win {
		t.Errorf("the clipboard's owner is %#x, not the popup %#x", o, h.win)
	}
	if got := cb.read(); got != "xghp_pasted" {
		t.Errorf("copied %q", got)
	}
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "xghp_pasted"})

	q := inputReq
	q.Input = &Input{Hidden: true}
	h = start(t, q)
	time.Sleep(readyDelay)
	cb = h.clipboard("s3cret")
	h.chord(ksCtrlL, 'v')
	h.settle()
	h.chord(ksCtrlL, 'a')
	h.chord(ksCtrlL, 'c')
	h.chord(ksCtrlL, 'x')
	h.settle()
	if o := h.owner(); o != cb.win {
		t.Errorf("a hidden field took the clipboard: owner %#x", o)
	}
	h.key(ksReturn)
	h.want(Result{Answer: "ok", Text: "s3cret"})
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
