package popup

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

func init() {
	// xgb tells of a missing Xauthority on stderr; Show's errors say
	// what matters.
	xgb.Logger = log.New(io.Discard, "", 0)
}

// readyDelay is how long after the window shows that it takes no answer:
// a key meant for another window (Enter, typed just as it shows) must
// not answer.
const readyDelay = 600 * time.Millisecond

// Show shows q on the X display (DISPLAY if ""), waits for the answer and
// closes the window. ctx ends it early (an error); q's timeout is a
// Result.
func Show(ctx context.Context, q Request, display string) (Result, error) {
	if err := q.Check(); err != nil {
		return Result{}, err
	}
	if display == "" {
		display = os.Getenv("DISPLAY")
	}
	if display == "" {
		return Result{}, errors.New("no X display: DISPLAY is empty")
	}
	c, err := xgb.NewConnDisplay(display)
	if err != nil {
		return Result{}, fmt.Errorf("X display %s: %w", display, err)
	}
	defer c.Close()
	return show(ctx, c, q, options{})
}

// options are for tests.
type options struct {
	// ready gets the window and its layout once it is drawn.
	ready func(xproto.Window, layout)
	// core draws with the core protocol even if there is RENDER.
	core bool
}

// painter draws on the window. renderPainter uses XRender (glyphs and
// masks with alpha, sent once); corePainter only the core protocol, for
// a display that hides RENDER (an untrusted ssh -X client): its glyphs
// and corners are blended with the colour they lie on and sent once per
// colour.
type painter interface {
	fill(col uint32, rs ...image.Rectangle)
	// roundRect fills r with corners of radius rad, on a background bg.
	roundRect(col, bg uint32, r image.Rectangle, rad int)
	text(t text)
	// prepare sends what text(t) needs, so it costs little later.
	prepare(t text)
}

// window is one question on a display.
type window struct {
	c     *xgb.Conn
	win   xproto.Window
	p     painter
	q     Request
	l     layout
	atoms map[string]xproto.Atom

	keys    []xproto.Keysym
	perKey  int
	minKey  xproto.Keycode
	hover   int
	pressed int
	focus   int
	readyAt time.Time
}

func show(ctx context.Context, c *xgb.Conn, q Request, o options) (Result, error) {
	setup := xproto.Setup(c)
	s := setup.DefaultScreen(c)
	scale := dpiScale(c, s.Root)
	fs, err := newFaces(scale)
	if err != nil {
		return Result{}, err
	}
	w := &window{
		c: c, q: q, l: newLayout(q, fs, scale), atoms: map[string]xproto.Atom{},
		hover: -1, pressed: -1, focus: q.FocusIndex(),
	}
	if err := w.create(s); err != nil {
		return Result{}, err
	}
	defer xproto.DestroyWindow(c, w.win)
	if !o.core {
		w.p, err = newRenderPainter(c, w.win, s)
	}
	if w.p == nil {
		if w.p, err = newCorePainter(c, w.win, setup, s); err != nil {
			return Result{}, err
		}
	}
	// What the buttons need in each of their states, before the window
	// shows: a hover then costs only a few requests.
	for _, lab := range w.l.Labels {
		for _, bg := range []uint32{colButton, colHover, colPress} {
			lab.BG = bg
			w.p.prepare(lab)
		}
	}
	if err := w.keymap(setup); err != nil {
		return Result{}, err
	}
	xproto.MapWindow(c, w.win)
	// Ask for the focus (a window manager may refuse: then the urgency
	// hint marks it; an untrusted ssh -X client may not send it at all).
	ev := xproto.ClientMessageEvent{Format: 32, Window: w.win, Type: w.atom("_NET_ACTIVE_WINDOW"),
		Data: xproto.ClientMessageDataUnionData32New([]uint32{1, 0, 0, 0, 0})}
	xproto.SendEvent(c, false, s.Root,
		xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(ev.Bytes()))

	events := make(chan xgb.Event)
	lost := make(chan struct{})
	go func() {
		for {
			ev, xerr := c.WaitForEvent()
			if ev == nil && xerr == nil {
				close(lost)
				return
			}
			if ev != nil {
				select {
				case events <- ev:
				case <-ctx.Done():
					return
				}
			}
			// An X error (a request the server refused, such as one an
			// untrusted ssh -X client may not send) changes nothing.
		}
	}()
	timeout := time.NewTimer(q.Timeout())
	defer timeout.Stop()
	drawn := false
	for {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-lost:
			return Result{}, errors.New("the X display closed the connection")
		case <-timeout.C:
			return Result{Closed: ClosedTimeout}, nil
		case ev := <-events:
			if r, done := w.handle(ev); done {
				return r, nil
			}
			if !drawn && !w.readyAt.IsZero() {
				drawn = true
				if o.ready != nil {
					o.ready(w.win, w.l)
				}
			}
		}
	}
}

func (w *window) atom(name string) xproto.Atom {
	if a, ok := w.atoms[name]; ok {
		return a
	}
	r, err := xproto.InternAtom(w.c, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	w.atoms[name] = r.Atom
	return r.Atom
}

func (w *window) prop(name, typ string, format byte, data []byte) {
	t := xproto.Atom(xproto.AtomString)
	if typ != "" {
		t = w.atom(typ)
	}
	n := uint32(len(data)) / uint32(format/8)
	xproto.ChangeProperty(w.c, xproto.PropModeReplace, w.win, w.atom(name), t, format, n, data)
}

func u32s(vs ...uint32) []byte {
	b := make([]byte, 4*len(vs))
	for i, v := range vs {
		xgb.Put32(b[4*i:], v)
	}
	return b
}

// create makes the window and its hints (not mapped yet).
func (w *window) create(s *xproto.ScreenInfo) error {
	var err error
	if w.win, err = xproto.NewWindowId(w.c); err != nil {
		return err
	}
	x := max(0, (int(s.WidthInPixels)-w.l.W)/2)
	y := max(0, (int(s.HeightInPixels)-w.l.H)/3)
	mask := uint32(xproto.EventMaskExposure | xproto.EventMaskKeyPress | xproto.EventMaskButtonPress |
		xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion | xproto.EventMaskLeaveWindow |
		xproto.EventMaskStructureNotify)
	if err := xproto.CreateWindowChecked(w.c, s.RootDepth, w.win, s.Root, int16(x), int16(y),
		uint16(w.l.W), uint16(w.l.H), 0, xproto.WindowClassInputOutput, s.RootVisual,
		xproto.CwBackPixel|xproto.CwEventMask, []uint32{0, mask}).Check(); err != nil {
		return fmt.Errorf("X window: %w", err)
	}
	title := w.q.Title()
	w.prop("_NET_WM_NAME", "UTF8_STRING", 8, []byte(title))
	w.prop("WM_NAME", "", 8, []byte(title))
	w.prop("WM_CLASS", "", 8, []byte("vmchamp-popup\x00vmchamp\x00"))
	w.prop("_NET_WM_WINDOW_TYPE", "ATOM", 32, u32s(uint32(w.atom("_NET_WM_WINDOW_TYPE_DIALOG"))))
	w.prop("_NET_WM_STATE", "ATOM", 32, u32s(uint32(w.atom("_NET_WM_STATE_ABOVE")), uint32(w.atom("_NET_WM_STATE_DEMANDS_ATTENTION"))))
	w.prop("WM_PROTOCOLS", "ATOM", 32, u32s(uint32(w.atom("WM_DELETE_WINDOW"))))
	// WM_HINTS: input, urgency.
	w.prop("WM_HINTS", "WM_HINTS", 32, u32s(1|256, 1, 0, 0, 0, 0, 0, 0, 0))
	// WM_NORMAL_HINTS: program position and size, fixed size.
	ww, hh := uint32(w.l.W), uint32(w.l.H)
	w.prop("WM_NORMAL_HINTS", "WM_SIZE_HINTS", 32, u32s(4|8|16|32, uint32(x), uint32(y), ww, hh, ww, hh, ww, hh, 0, 0, 0, 0, 0, 0, 0, 0, 0))
	return nil
}

// keymap reads the display's keyboard map (keycode to keysyms).
func (w *window) keymap(setup *xproto.SetupInfo) error {
	n := byte(setup.MaxKeycode - setup.MinKeycode + 1)
	km, err := xproto.GetKeyboardMapping(w.c, setup.MinKeycode, n).Reply()
	if err != nil {
		return err
	}
	w.keys, w.perKey, w.minKey = km.Keysyms, int(km.KeysymsPerKeycode), setup.MinKeycode
	return nil
}

func (w *window) keysym(code xproto.Keycode, shift bool) xproto.Keysym {
	i := (int(code) - int(w.minKey)) * w.perKey
	if i < 0 || i+1 >= len(w.keys) || w.perKey < 2 {
		return 0
	}
	if shift && w.keys[i+1] != 0 {
		return w.keys[i+1]
	}
	return w.keys[i]
}

// Keysyms the window knows.
const (
	ksTab      = 0xff09
	ksLeftTab  = 0xfe20
	ksReturn   = 0xff0d
	ksKPEnter  = 0xff8d
	ksEscape   = 0xff1b
	ksLeft     = 0xff51
	ksRight    = 0xff53
	ksSpace    = 0x0020
	shiftState = xproto.ModMaskShift
)

// handle does what ev asks; done with the result once answered.
func (w *window) handle(ev xgb.Event) (Result, bool) {
	switch e := ev.(type) {
	case xproto.ExposeEvent:
		if e.Count == 0 {
			w.drawAll()
			if w.readyAt.IsZero() {
				w.readyAt = time.Now().Add(readyDelay)
			}
		}
	case xproto.ClientMessageEvent:
		if e.Type == w.atom("WM_PROTOCOLS") && xproto.Atom(e.Data.Data32[0]) == w.atom("WM_DELETE_WINDOW") {
			return Result{Closed: ClosedWindow}, true
		}
	case xproto.MotionNotifyEvent:
		w.setHover(w.at(int(e.EventX), int(e.EventY)))
	case xproto.LeaveNotifyEvent:
		w.setHover(-1)
	case xproto.ButtonPressEvent:
		if e.Detail == 1 {
			if i := w.at(int(e.EventX), int(e.EventY)); i >= 0 {
				w.pressed = i
				w.drawButton(i)
			}
		}
	case xproto.ButtonReleaseEvent:
		if e.Detail == 1 && w.pressed >= 0 {
			i := w.pressed
			w.pressed = -1
			w.drawButton(i)
			if w.at(int(e.EventX), int(e.EventY)) == i {
				return w.answer(i)
			}
		}
	case xproto.KeyPressEvent:
		switch w.keysym(e.Detail, e.State&shiftState != 0) {
		case ksTab:
			if e.State&shiftState != 0 {
				w.setFocus(w.focus - 1)
			} else {
				w.setFocus(w.focus + 1)
			}
		case ksLeftTab, ksLeft:
			w.setFocus(w.focus - 1)
		case ksRight:
			w.setFocus(w.focus + 1)
		case ksReturn, ksKPEnter, ksSpace:
			return w.answer(w.focus)
		case ksEscape:
			return Result{Closed: ClosedEscape}, true
		}
	}
	return Result{}, false
}

// answer is button i's answer, unless the window is too new to take one.
func (w *window) answer(i int) (Result, bool) {
	if w.readyAt.IsZero() || time.Now().Before(w.readyAt) {
		return Result{}, false
	}
	return Result{Answer: w.q.Buttons[i].ID}, true
}

// at is the button at x, y; -1: none.
func (w *window) at(x, y int) int {
	for i, r := range w.l.Buttons {
		if image.Pt(x, y).In(r) {
			return i
		}
	}
	return -1
}

func (w *window) setHover(i int) {
	if i == w.hover {
		return
	}
	old := w.hover
	w.hover = i
	if old >= 0 {
		w.drawButton(old)
	}
	if i >= 0 {
		w.drawButton(i)
	}
}

func (w *window) setFocus(i int) {
	n := len(w.l.Buttons)
	i = (i%n + n) % n
	if i == w.focus {
		return
	}
	old := w.focus
	w.focus = i
	w.drawButton(old)
	w.drawButton(i)
}

func (w *window) drawAll() {
	w.p.fill(colBG, image.Rect(0, 0, w.l.W, w.l.H))
	w.p.fill(colAccent, w.l.Accent)
	if !w.l.Quote.Empty() {
		w.p.roundRect(colQuoteLine, colBG, w.l.Quote, w.l.Radius)
		one := max(1, w.l.Radius/7)
		w.p.roundRect(colQuoteBG, colQuoteLine, w.l.Quote.Inset(one), w.l.Radius-one)
	}
	for _, t := range w.l.Texts {
		w.p.text(t)
	}
	for i := range w.l.Buttons {
		w.drawButton(i)
	}
}

// drawButton draws button i as it is now (hovered, pressed, focused):
// only its own few rectangles and glyphs.
func (w *window) drawButton(i int) {
	r := w.l.Buttons[i]
	ring := max(2, int(math.Round(float64(w.l.Radius)*2/7)))
	w.p.fill(colBG, r.Inset(-ring-1))
	under := uint32(colBG)
	if i == w.focus {
		w.p.roundRect(colAccent, colBG, r.Inset(-ring), w.l.Radius+ring)
		under = colAccent
	}
	col := uint32(colButton)
	switch {
	case i == w.pressed && i == w.hover:
		col = colPress
	case i == w.hover:
		col = colHover
	}
	w.p.roundRect(col, under, r, w.l.Radius)
	lab := w.l.Labels[i]
	lab.BG = col
	w.p.text(lab)
}

// glyph is one rune of a face, rasterised: its alpha (W×H, no padding)
// lies at X, Y from the dot; Adv is how far the dot moves.
type glyph struct {
	W, H, X, Y int
	Adv        int
	Alpha      []byte
}

func rasterise(f font.Face, r rune) glyph {
	dr, mask, mp, adv, ok := f.Glyph(fixed.P(0, 0), r)
	if !ok {
		a, _ := f.GlyphAdvance(r)
		return glyph{Adv: a.Round()}
	}
	g := glyph{W: dr.Dx(), H: dr.Dy(), X: dr.Min.X, Y: dr.Min.Y, Adv: adv.Round()}
	if dr.Empty() {
		return g
	}
	a := image.NewAlpha(image.Rect(0, 0, g.W, g.H))
	draw.Draw(a, a.Bounds(), mask, mp, draw.Src)
	g.Alpha = a.Pix
	return g
}

// disc is an antialiased disc of radius rad: its alpha, 2rad × 2rad.
func disc(rad int) []byte {
	d := 2 * rad
	out := make([]byte, d*d)
	const ss = 4
	r2 := float64(rad * rad)
	for y := 0; y < d; y++ {
		for x := 0; x < d; x++ {
			in := 0
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					dx := float64(x) + (float64(sx)+0.5)/ss - float64(rad)
					dy := float64(y) + (float64(sy)+0.5)/ss - float64(rad)
					if dx*dx+dy*dy <= r2 {
						in++
					}
				}
			}
			out[y*d+x] = byte(in * 255 / (ss * ss))
		}
	}
	return out
}

// roundParts are the three rectangles of a rounded rectangle without
// its corners, and the clamped radius.
func roundParts(r image.Rectangle, rad int) ([]image.Rectangle, int) {
	rad = min(rad, r.Dx()/2, r.Dy()/2)
	if rad < 1 {
		return []image.Rectangle{r}, 0
	}
	return []image.Rectangle{
		image.Rect(r.Min.X, r.Min.Y+rad, r.Max.X, r.Max.Y-rad),
		image.Rect(r.Min.X+rad, r.Min.Y, r.Max.X-rad, r.Min.Y+rad),
		image.Rect(r.Min.X+rad, r.Max.Y-rad, r.Max.X-rad, r.Max.Y),
	}, rad
}

// corners are, for a rounded rectangle r of radius rad: where each
// corner's quarter of the disc starts in the disc, and where it goes.
func corners(r image.Rectangle, rad int) [4][2]image.Point {
	return [4][2]image.Point{
		{{0, 0}, {r.Min.X, r.Min.Y}},
		{{rad, 0}, {r.Max.X - rad, r.Min.Y}},
		{{0, rad}, {r.Min.X, r.Max.Y - rad}},
		{{rad, rad}, {r.Max.X - rad, r.Max.Y - rad}},
	}
}

func xrect(r image.Rectangle) xproto.Rectangle {
	return xproto.Rectangle{X: int16(r.Min.X), Y: int16(r.Min.Y), Width: uint16(max(0, r.Dx())), Height: uint16(max(0, r.Dy()))}
}

func xrects(rs []image.Rectangle) []xproto.Rectangle {
	xs := make([]xproto.Rectangle, 0, len(rs))
	for _, r := range rs {
		if !r.Empty() {
			xs = append(xs, xrect(r))
		}
	}
	return xs
}

// dpiScale is the display's scale: VMCHAMP_POPUP_SCALE if set, else
// Xft.dpi (from RESOURCE_MANAGER) / 96, between 1 and 3 in steps of 1/4.
func dpiScale(c *xgb.Conn, root xproto.Window) float64 {
	pick := func(v float64) float64 {
		return math.Min(3, math.Max(1, math.Round(v*4)/4))
	}
	if v, err := strconv.ParseFloat(os.Getenv("VMCHAMP_POPUP_SCALE"), 64); err == nil {
		return pick(v)
	}
	r, err := xproto.GetProperty(c, false, root, xproto.AtomResourceManager, xproto.AtomString, 0, 1<<16).Reply()
	if err != nil {
		return 1
	}
	for _, line := range strings.Split(string(r.Value), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Xft.dpi" {
			if dpi, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return pick(dpi / 96)
			}
		}
	}
	return 1
}
