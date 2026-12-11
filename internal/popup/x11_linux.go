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
	"unicode"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/render"
	"github.com/jezek/xgb/xfixes"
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
// Result. shown, if not nil, is called once the window is drawn.
func Show(ctx context.Context, q Request, display string, shown func()) (Result, error) {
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
	return show(ctx, c, q, func(xproto.Window, layout) {
		if shown != nil {
			shown()
		}
	})
}

// window is one question on a display.
type window struct {
	c      *xgb.Conn
	win    xproto.Window
	pic    render.Picture
	a8     render.Pictformat
	argb   render.Pictformat // ARGB32, for the text cursor; 0: none
	setup  *xproto.SetupInfo
	res    map[string]string // the display's X resources
	scale  float64
	gc8    xproto.Gcontext
	q      Request
	l      layout
	solids map[uint32]render.Picture
	sets   map[font.Face]*glyphset
	masks  map[int]render.Picture // circles by radius
	atoms  map[string]xproto.Atom

	keys    []xproto.Keysym
	perKey  int
	minKey  xproto.Keycode
	hover   int
	pressed int
	focus   int // the button with the keyboard, -1: the field
	readyAt time.Time

	in     *field // what is typed into the Input; nil: none
	hidden bool   // the Input shows dots

	dragging  bool // button 1 went down in the field: motion selects
	lastClick xproto.Timestamp
	lastX     int
	clip      string // what the window put on the clipboard; "": nothing
}

type glyphset struct {
	id   render.Glyphset
	sent map[rune]bool
}

// errNoRender: the display does not let the client use RENDER. Over ssh
// that is an untrusted X11 forwarding (ssh -X without ForwardX11Trusted),
// which hides RENDER; the popup wants a trusted one.
var errNoRender = errors.New("the X display gives this program no RENDER extension: " +
	"over ssh, forward X11 trusted (ssh -Y, or ForwardX11Trusted yes in ~/.ssh/config)")

// show is Show on the connection c; ready, if not nil, gets the window
// and its layout once it is drawn (tests drive it from there).
func show(ctx context.Context, c *xgb.Conn, q Request, ready func(xproto.Window, layout)) (Result, error) {
	if err := render.Init(c); err != nil {
		return Result{}, errNoRender
	}
	setup := xproto.Setup(c)
	s := setup.DefaultScreen(c)
	res := resources(c, s.Root)
	scale := dpiScale(res)
	fs, err := newFaces(scale)
	if err != nil {
		return Result{}, err
	}
	w := &window{
		c: c, q: q, l: newLayout(q, fs, scale), setup: setup, res: res, scale: scale,
		solids: map[uint32]render.Picture{}, sets: map[font.Face]*glyphset{},
		masks: map[int]render.Picture{}, atoms: map[string]xproto.Atom{},
		hover: -1, pressed: -1, focus: q.FocusIndex(),
	}
	if q.Input != nil {
		w.in, w.hidden, w.focus = &field{}, q.Input.Hidden, -1
	}
	if err := w.create(s); err != nil {
		return Result{}, err
	}
	defer xproto.DestroyWindow(c, w.win)
	if err := w.keymap(setup); err != nil {
		return Result{}, err
	}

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
			// An X error (a request the server refused, such as a hint
			// a window manager refuses) changes nothing.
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
				if ready != nil {
					ready(w.win, w.l)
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

// create makes the window, its hints and pictures, and maps it.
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
		xproto.CwBackPixel|xproto.CwEventMask, []uint32{colBG, mask}).Check(); err != nil {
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

	formats, err := render.QueryPictFormats(w.c).Reply()
	if err != nil {
		return err
	}
	var winFmt render.Pictformat
	for _, sc := range formats.Screens {
		for _, d := range sc.Depths {
			for _, v := range d.Visuals {
				if v.Visual == s.RootVisual {
					winFmt = v.Format
				}
			}
		}
	}
	for _, f := range formats.Formats {
		d := f.Direct
		if f.Depth == 8 && f.Type == render.PictTypeDirect && d.AlphaMask == 0xff && d.RedMask == 0 {
			w.a8 = f.Id
		}
		if f.Depth == 32 && f.Type == render.PictTypeDirect && d.AlphaMask == 0xff && d.AlphaShift == 24 &&
			d.RedMask == 0xff && d.RedShift == 16 && d.GreenMask == 0xff && d.GreenShift == 8 && d.BlueMask == 0xff && d.BlueShift == 0 {
			w.argb = f.Id
		}
	}
	if winFmt == 0 || w.a8 == 0 {
		return errors.New("the X display's RENDER has no format for the window or for glyphs")
	}
	if w.pic, err = render.NewPictureId(w.c); err != nil {
		return err
	}
	render.CreatePicture(w.c, w.pic, xproto.Drawable(w.win), winFmt, 0, nil)
	if !w.l.Field.Empty() {
		w.textCursor(w.setup, w.res, w.scale)
	}
	xproto.MapSubwindows(w.c, w.win)
	xproto.MapWindow(w.c, w.win)
	// Ask for the focus (a window manager may refuse: then the urgency
	// hint marks it).
	ev := xproto.ClientMessageEvent{Format: 32, Window: w.win, Type: w.atom("_NET_ACTIVE_WINDOW"),
		Data: xproto.ClientMessageDataUnionData32New([]uint32{1, 0, 0, 0, 0})}
	xproto.SendEvent(w.c, false, s.Root,
		xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(ev.Bytes()))
	return nil
}

// xcXterm is the text cursor (the I-beam) of the X cursor font; its mask
// is the next glyph.
const xcXterm = 152

// textCursor puts an InputOnly window with the text cursor over the
// field: the display shows it while the pointer is over it, with
// nothing sent on a move. Its events go on to the window (it selects
// none). The cursor: the theme's (as libXcursor finds it: XCURSOR_THEME,
// Xcursor.theme, "default"; the files where the popup runs), else an
// I-beam of its own in the colours of the cursor shown now (the
// display's theme, when its files are on the user's side only); on a
// display without ARGB cursors the cursor font's.
func (w *window) textCursor(setup *xproto.SetupInfo, res map[string]string, scale float64) {
	size := cursorSize(res, scale)
	theme := os.Getenv("XCURSOR_THEME")
	if theme == "" {
		theme = res["Xcursor.theme"]
	}
	img := themeCursor(theme, textCursorNames, size, cursorPath(os.Getenv))
	if img == nil {
		fill, rim, ok := cursorColours(w.pointerCursor())
		if !ok {
			fill, rim = 0x000000, 0xffffff
		}
		img = ibeam(size, fill, rim)
	}
	cid, ok := w.argbCursor(setup, img)
	if !ok {
		if cid, ok = w.fontCursor(); !ok {
			return
		}
	}
	defer xproto.FreeCursor(w.c, cid)
	over, err := xproto.NewWindowId(w.c)
	if err != nil {
		return
	}
	r := w.l.Field
	xproto.CreateWindow(w.c, 0, over, w.win, int16(r.Min.X), int16(r.Min.Y), uint16(r.Dx()), uint16(r.Dy()), 0,
		xproto.WindowClassInputOnly, 0, xproto.CwCursor, []uint32{uint32(cid)})
}

// pointerCursor is the cursor the display shows now (XFixes), such as
// the theme's arrow on the desktop; nil without XFixes.
func (w *window) pointerCursor() *cursorImage {
	if xfixes.Init(w.c) != nil {
		return nil
	}
	if _, err := xfixes.QueryVersion(w.c, 4, 0).Reply(); err != nil {
		return nil
	}
	r, err := xfixes.GetCursorImage(w.c).Reply()
	if err != nil || r.Width == 0 || r.Width > maxCursorSide || r.Height > maxCursorSide ||
		len(r.CursorImage) != int(r.Width)*int(r.Height) {
		return nil
	}
	return &cursorImage{W: int(r.Width), H: int(r.Height), Pix: r.CursorImage}
}

// argbCursor makes a cursor of img with RENDER (an ARGB picture, sent
// once); false if the display has no format for it.
func (w *window) argbCursor(setup *xproto.SetupInfo, img *cursorImage) (xproto.Cursor, bool) {
	if w.argb == 0 {
		return 0, false
	}
	pm, err := xproto.NewPixmapId(w.c)
	if err != nil {
		return 0, false
	}
	if xproto.CreatePixmapChecked(w.c, 32, pm, xproto.Drawable(w.win), uint16(img.W), uint16(img.H)).Check() != nil {
		return 0, false
	}
	defer xproto.FreePixmap(w.c, pm)
	gc, err := xproto.NewGcontextId(w.c)
	if err != nil {
		return 0, false
	}
	xproto.CreateGC(w.c, gc, xproto.Drawable(pm), 0, nil)
	defer xproto.FreeGC(w.c, gc)
	data := make([]byte, 4*len(img.Pix))
	for i, p := range img.Pix {
		if setup.ImageByteOrder == xproto.ImageOrderMSBFirst {
			data[4*i], data[4*i+1], data[4*i+2], data[4*i+3] = byte(p>>24), byte(p>>16), byte(p>>8), byte(p)
		} else {
			data[4*i], data[4*i+1], data[4*i+2], data[4*i+3] = byte(p), byte(p>>8), byte(p>>16), byte(p>>24)
		}
	}
	xproto.PutImage(w.c, xproto.ImageFormatZPixmap, xproto.Drawable(pm), gc, uint16(img.W), uint16(img.H), 0, 0, 0, 32, data)
	pic, err := render.NewPictureId(w.c)
	if err != nil {
		return 0, false
	}
	render.CreatePicture(w.c, pic, xproto.Drawable(pm), w.argb, 0, nil)
	defer render.FreePicture(w.c, pic)
	cid, err := xproto.NewCursorId(w.c)
	if err != nil {
		return 0, false
	}
	if render.CreateCursorChecked(w.c, cid, pic, uint16(img.XHot), uint16(img.YHot)).Check() != nil {
		return 0, false
	}
	return cid, true
}

// fontCursor is the cursor font's text cursor (black and white).
func (w *window) fontCursor() (xproto.Cursor, bool) {
	fid, err := xproto.NewFontId(w.c)
	if err != nil {
		return 0, false
	}
	if xproto.OpenFontChecked(w.c, fid, uint16(len("cursor")), "cursor").Check() != nil {
		return 0, false
	}
	defer xproto.CloseFont(w.c, fid)
	cid, err := xproto.NewCursorId(w.c)
	if err != nil {
		return 0, false
	}
	xproto.CreateGlyphCursor(w.c, cid, fid, fid, xcXterm, xcXterm+1, 0, 0, 0, 0xffff, 0xffff, 0xffff)
	return cid, true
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

// typed is the keysym key code types with the modifiers of state: Shift,
// AltGr (ISO_Level3_Shift, Mod5: the third and fourth keysym of a
// key) and NumLock (Mod2: the keypad's digits).
func (w *window) typed(code xproto.Keycode, state uint16) xproto.Keysym {
	i := (int(code) - int(w.minKey)) * w.perKey
	if i < 0 || i+w.perKey > len(w.keys) || w.perKey < 2 {
		return 0
	}
	ks := w.keys[i : i+w.perKey]
	base := 0
	if state&xproto.ModMask5 != 0 && w.perKey > 4 && ks[4] != 0 {
		base = 4
	}
	shift := state&shiftState != 0
	if state&xproto.ModMask2 != 0 && ks[base+1] >= 0xff80 && ks[base+1] <= 0xffbd {
		shift = !shift
	}
	if shift && ks[base+1] != 0 {
		return ks[base+1]
	}
	return ks[base]
}

// Keysyms the window knows.
const (
	ksTab       = 0xff09
	ksLeftTab   = 0xfe20
	ksReturn    = 0xff0d
	ksKPEnter   = 0xff8d
	ksEscape    = 0xff1b
	ksLeft      = 0xff51
	ksRight     = 0xff53
	ksHome      = 0xff50
	ksEnd       = 0xff57
	ksBackSpace = 0xff08
	ksDelete    = 0xffff
	ksKPLeft    = 0xff96
	ksKPRight   = 0xff98
	ksKPHome    = 0xff95
	ksKPEnd     = 0xff9c
	ksKPDelete  = 0xff9f
	ksInsert    = 0xff63
	ksKPInsert  = 0xff9e
	ksSpace     = 0x0020
	shiftState  = xproto.ModMaskShift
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
		if w.dragging {
			if w.in.move(w.fieldAt(int(e.EventX)), true) {
				w.drawTyped()
			}
			break
		}
		w.setHover(w.at(int(e.EventX), int(e.EventY)))
	case xproto.LeaveNotifyEvent:
		w.setHover(-1)
	case xproto.ButtonPressEvent:
		if e.Detail == 1 {
			if i := w.at(int(e.EventX), int(e.EventY)); i >= 0 {
				w.pressed = i
				w.drawButton(i)
			} else if w.in != nil && image.Pt(int(e.EventX), int(e.EventY)).In(w.l.Field) {
				w.clickField(e)
			}
		}
	case xproto.ButtonReleaseEvent:
		if e.Detail == 1 {
			w.dragging = false
		}
		if e.Detail == 1 && w.pressed >= 0 {
			i := w.pressed
			w.pressed = -1
			w.drawButton(i)
			if w.at(int(e.EventX), int(e.EventY)) == i {
				return w.answer(i)
			}
		}
	case xproto.KeyPressEvent:
		if w.focus == -1 && w.edit(e) {
			break
		}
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
			if w.focus == -1 {
				// Enter in the field: the request's focus button.
				return w.answer(w.q.FocusIndex())
			}
			return w.answer(w.focus)
		case ksEscape:
			return Result{Closed: ClosedEscape}, true
		}
	case xproto.SelectionNotifyEvent:
		w.pasted(e)
	case xproto.SelectionRequestEvent:
		w.giveClipboard(e)
	case xproto.SelectionClearEvent:
		w.clip = ""
	}
	return Result{}, false
}

// fieldAt is the rune index of the field at window x.
func (w *window) fieldAt(x int) int {
	return w.in.at(w.l.Typed.Face, x-w.l.Typed.X, w.hidden)
}

// clickField: a click puts the cursor there (Shift: the selection grows
// to there) and dragging selects; a double click selects the word.
func (w *window) clickField(e xproto.ButtonPressEvent) {
	i := w.fieldAt(int(e.EventX))
	double := e.Time-w.lastClick < 400 && abs(int(e.EventX)-w.lastX) < 5
	w.lastClick, w.lastX = e.Time, int(e.EventX)
	var changed bool
	if double {
		changed = w.in.selectWord(i)
		w.lastClick = 0 // a third click is a new first
	} else {
		changed = w.in.move(i, e.State&shiftState != 0)
		w.dragging = true
	}
	if w.focus != -1 {
		w.setFocus(-1)
	} else if changed {
		w.drawTyped()
	}
}

// copySel puts the selection on the clipboard (CLIPBOARD; the window
// answers who asks for it while it is open). Not from a hidden field.
func (w *window) copySel(t xproto.Timestamp) {
	if w.hidden {
		return
	}
	if s := w.in.selected(); s != "" {
		w.clip = s
		xproto.SetSelectionOwner(w.c, w.win, w.atom("CLIPBOARD"), t)
	}
}

// paste asks the clipboard's owner for its text (pasted gets it).
func (w *window) paste(t xproto.Timestamp) {
	xproto.ConvertSelection(w.c, w.win, w.atom("CLIPBOARD"), w.atom("UTF8_STRING"), w.atom("POPUP_PASTE"), t)
}

// pasted puts the clipboard's text, now on the window, into the field:
// UTF8_STRING, else (asked for next) Latin-1 STRING; at most what the
// field takes, no INCR transfer.
func (w *window) pasted(e xproto.SelectionNotifyEvent) {
	if w.in == nil || e.Requestor != w.win {
		return
	}
	if e.Property == xproto.AtomNone {
		if e.Target == w.atom("UTF8_STRING") {
			xproto.ConvertSelection(w.c, w.win, e.Selection, xproto.AtomString, w.atom("POPUP_PASTE"), e.Time)
		}
		return
	}
	r, err := xproto.GetProperty(w.c, true, w.win, e.Property, xproto.GetPropertyTypeAny, 0, MaxInput).Reply()
	if err != nil || r.Format != 8 || r.Type == w.atom("INCR") {
		return
	}
	s := string(r.Value)
	if r.Type == xproto.AtomString {
		rs := make([]rune, len(r.Value))
		for i, b := range r.Value {
			rs[i] = rune(b)
		}
		s = string(rs)
	}
	if w.in.paste(s) {
		w.drawTyped()
	}
}

// giveClipboard answers who asks for the text the window put on the
// clipboard: as UTF8_STRING, STRING (Latin-1, "?" for the rest), or the
// list of those (TARGETS).
func (w *window) giveClipboard(e xproto.SelectionRequestEvent) {
	prop := e.Property
	if prop == xproto.AtomNone {
		prop = e.Target // an obsolete client
	}
	ok := e.Selection == w.atom("CLIPBOARD") && w.clip != ""
	if ok {
		switch e.Target {
		case w.atom("TARGETS"):
			ts := u32s(uint32(w.atom("TARGETS")), uint32(w.atom("UTF8_STRING")), uint32(xproto.AtomString))
			xproto.ChangeProperty(w.c, xproto.PropModeReplace, e.Requestor, prop, xproto.AtomAtom, 32, uint32(len(ts)/4), ts)
		case w.atom("UTF8_STRING"):
			xproto.ChangeProperty(w.c, xproto.PropModeReplace, e.Requestor, prop, w.atom("UTF8_STRING"), 8, uint32(len(w.clip)), []byte(w.clip))
		case xproto.AtomString:
			var b []byte
			for _, r := range w.clip {
				if r > 0xff {
					r = '?'
				}
				b = append(b, byte(r))
			}
			xproto.ChangeProperty(w.c, xproto.PropModeReplace, e.Requestor, prop, xproto.AtomString, 8, uint32(len(b)), b)
		default:
			ok = false
		}
	}
	if !ok {
		prop = xproto.AtomNone
	}
	ev := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: prop}
	xproto.SendEvent(w.c, false, e.Requestor, 0, string(ev.Bytes()))
}

// answer is button i's answer, unless the window is too new to take one.
func (w *window) answer(i int) (Result, bool) {
	if w.readyAt.IsZero() || time.Now().Before(w.readyAt) {
		return Result{}, false
	}
	r := Result{Answer: w.q.Buttons[i].ID}
	if w.in != nil {
		r.Text = string(w.in.r)
	}
	return r, true
}

// edit does what key e does in the field: true if it is the field's
// (typing, the cursor, selecting, deleting, the clipboard), false for
// the window's (Tab, Enter, Escape). Nothing is typed or pasted before
// the window takes answers: keys meant for another window stay out.
func (w *window) edit(e xproto.KeyPressEvent) bool {
	ks := w.typed(e.Detail, e.State)
	ctrl := e.State&xproto.ModMaskControl != 0
	shift := e.State&shiftState != 0
	early := w.readyAt.IsZero() || time.Now().Before(w.readyAt)
	f := w.in
	var changed bool
	switch {
	case ks == ksTab || ks == ksLeftTab || ks == ksReturn || ks == ksKPEnter || ks == ksEscape:
		return false
	case ctrl && (ks == ksInsert || ks == ksKPInsert):
		w.copySel(e.Time)
	case shift && (ks == ksInsert || ks == ksKPInsert):
		if !early {
			w.paste(e.Time)
		}
	case ctrl:
		// Ctrl+A selects all, C copies, X cuts, V pastes, U empties
		// the field; others do nothing.
		switch w.keysym(e.Detail, false) {
		case 'a':
			changed = f.selectAll()
		case 'c':
			w.copySel(e.Time)
		case 'x':
			if !w.hidden {
				w.copySel(e.Time)
				changed = f.cut()
			}
		case 'v':
			if !early {
				w.paste(e.Time)
			}
		case 'u':
			changed = f.clear()
		}
	case ks == ksLeft || ks == ksKPLeft:
		changed = f.left(shift)
	case ks == ksRight || ks == ksKPRight:
		changed = f.right(shift)
	case ks == ksHome || ks == ksKPHome:
		changed = f.move(0, shift)
	case ks == ksEnd || ks == ksKPEnd:
		changed = f.move(len(f.r), shift)
	case ks == ksBackSpace:
		changed = f.backspace()
	case ks == ksDelete || ks == ksKPDelete:
		changed = f.del()
	case e.State&xproto.ModMask1 != 0:
		// Alt+key types nothing.
	default:
		r, ok := keysymRune(uint32(ks))
		if !ok || early {
			break
		}
		if e.State&xproto.ModMaskLock != 0 && unicode.IsLetter(r) {
			if e.State&shiftState != 0 {
				r = unicode.ToLower(r)
			} else {
				r = unicode.ToUpper(r)
			}
		}
		changed = f.insert(r)
	}
	if changed {
		w.drawTyped()
	}
	return true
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

// setFocus gives the keyboard to button i, or to the field for -1 (if
// there is one); Tab goes round: the field, then the buttons.
func (w *window) setFocus(i int) {
	n, off := len(w.l.Buttons), 0
	if w.in != nil {
		off = 1
	}
	i = ((i+off)%(n+off)+n+off)%(n+off) - off
	if i == w.focus {
		return
	}
	old := w.focus
	w.focus = i
	for _, k := range []int{old, i} {
		if k == -1 {
			w.drawField()
		} else {
			w.drawButton(k)
		}
	}
}

// Drawing.

func rgb(c uint32) render.Color {
	return render.Color{Red: uint16(c>>16&0xff) * 0x101, Green: uint16(c>>8&0xff) * 0x101, Blue: uint16(c&0xff) * 0x101, Alpha: 0xffff}
}

func xrect(r image.Rectangle) xproto.Rectangle {
	return xproto.Rectangle{X: int16(r.Min.X), Y: int16(r.Min.Y), Width: uint16(max(0, r.Dx())), Height: uint16(max(0, r.Dy()))}
}

func (w *window) fill(col uint32, rs ...image.Rectangle) {
	xs := make([]xproto.Rectangle, 0, len(rs))
	for _, r := range rs {
		if !r.Empty() {
			xs = append(xs, xrect(r))
		}
	}
	if len(xs) > 0 {
		render.FillRectangles(w.c, render.PictOpOver, w.pic, rgb(col), xs)
	}
}

func (w *window) solid(col uint32) render.Picture {
	if p, ok := w.solids[col]; ok {
		return p
	}
	p, err := render.NewPictureId(w.c)
	if err != nil {
		return 0
	}
	render.CreateSolidFill(w.c, p, rgb(col))
	w.solids[col] = p
	return p
}

// circle is an antialiased disc of radius rad as an A8 picture (sent
// once per radius).
func (w *window) circle(rad int) render.Picture {
	if p, ok := w.masks[rad]; ok {
		return p
	}
	d := 2 * rad
	stride := (d + 3) &^ 3
	data := make([]byte, stride*d)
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
			data[y*stride+x] = byte(in * 255 / (ss * ss))
		}
	}
	pm, _ := xproto.NewPixmapId(w.c)
	xproto.CreatePixmap(w.c, 8, pm, xproto.Drawable(w.win), uint16(d), uint16(d))
	if w.gc8 == 0 {
		w.gc8, _ = xproto.NewGcontextId(w.c)
		xproto.CreateGC(w.c, w.gc8, xproto.Drawable(pm), 0, nil)
	}
	xproto.PutImage(w.c, xproto.ImageFormatZPixmap, xproto.Drawable(pm), w.gc8, uint16(d), uint16(d), 0, 0, 0, 8, data)
	p, _ := render.NewPictureId(w.c)
	render.CreatePicture(w.c, p, xproto.Drawable(pm), w.a8, 0, nil)
	xproto.FreePixmap(w.c, pm)
	w.masks[rad] = p
	return p
}

// roundRect fills r with rounded corners of radius rad.
func (w *window) roundRect(col uint32, r image.Rectangle, rad int) {
	rad = min(rad, r.Dx()/2, r.Dy()/2)
	if rad < 1 {
		w.fill(col, r)
		return
	}
	w.fill(col,
		image.Rect(r.Min.X, r.Min.Y+rad, r.Max.X, r.Max.Y-rad),
		image.Rect(r.Min.X+rad, r.Min.Y, r.Max.X-rad, r.Min.Y+rad),
		image.Rect(r.Min.X+rad, r.Max.Y-rad, r.Max.X-rad, r.Max.Y))
	src, mask := w.solid(col), w.circle(rad)
	for _, k := range [4][4]int{
		{0, 0, r.Min.X, r.Min.Y},
		{rad, 0, r.Max.X - rad, r.Min.Y},
		{0, rad, r.Min.X, r.Max.Y - rad},
		{rad, rad, r.Max.X - rad, r.Max.Y - rad},
	} {
		render.Composite(w.c, render.PictOpOver, src, mask, w.pic, 0, 0,
			int16(k[0]), int16(k[1]), int16(k[2]), int16(k[3]), uint16(rad), uint16(rad))
	}
}

// glyphs sends the glyphs of s in f not sent yet.
func (w *window) glyphs(f font.Face, s string) *glyphset {
	gs := w.sets[f]
	if gs == nil {
		id, err := render.NewGlyphsetId(w.c)
		if err != nil {
			return nil
		}
		render.CreateGlyphSet(w.c, id, w.a8)
		gs = &glyphset{id: id, sent: map[rune]bool{}}
		w.sets[f] = gs
	}
	for _, r := range s {
		if gs.sent[r] {
			continue
		}
		gs.sent[r] = true
		var info render.Glyphinfo
		var data []byte
		dr, mask, mp, adv, ok := f.Glyph(fixed.P(0, 0), r)
		if !ok {
			adv, _ = f.GlyphAdvance(r)
		} else if !dr.Empty() {
			gw, gh := dr.Dx(), dr.Dy()
			a := image.NewAlpha(image.Rect(0, 0, gw, gh))
			draw.Draw(a, a.Bounds(), mask, mp, draw.Src)
			stride := (gw + 3) &^ 3
			data = make([]byte, stride*gh)
			for y := 0; y < gh; y++ {
				copy(data[y*stride:], a.Pix[y*a.Stride:y*a.Stride+gw])
			}
			info.Width, info.Height = uint16(gw), uint16(gh)
			info.X, info.Y = int16(-dr.Min.X), int16(-dr.Min.Y)
		}
		info.XOff = int16(adv.Round())
		render.AddGlyphs(w.c, gs.id, 1, []uint32{uint32(r)}, []render.Glyphinfo{info}, data)
	}
	return gs
}

// text draws t: its glyphs by index (sent once each).
func (w *window) text(t text) {
	if t.S == "" {
		return
	}
	gs := w.glyphs(t.Face, t.S)
	if gs == nil {
		return
	}
	rs := []rune(t.S)
	var cmds []byte
	for i := 0; i < len(rs); i += 254 {
		chunk := rs[i:min(i+254, len(rs))]
		el := make([]byte, 8+4*len(chunk))
		el[0] = byte(len(chunk))
		if i == 0 {
			xgb.Put16(el[4:], uint16(int16(t.X)))
			xgb.Put16(el[6:], uint16(int16(t.Y)))
		}
		for k, r := range chunk {
			xgb.Put32(el[8+4*k:], uint32(r))
		}
		cmds = append(cmds, el...)
	}
	render.CompositeGlyphs32(w.c, render.PictOpOver, w.solid(t.Colour), w.pic, 0, gs.id, 0, 0, cmds)
}

func (w *window) drawAll() {
	w.fill(colBG, image.Rect(0, 0, w.l.W, w.l.H))
	w.fill(colAccent, w.l.Accent)
	if !w.l.Quote.Empty() {
		w.roundRect(colQuoteLine, w.l.Quote, w.l.Radius)
		one := max(1, w.l.Radius/7)
		w.roundRect(colQuoteBG, w.l.Quote.Inset(one), w.l.Radius-one)
	}
	for _, t := range w.l.Texts {
		w.text(t)
	}
	for i := range w.l.Buttons {
		w.drawButton(i)
	}
	if w.in != nil {
		w.drawField()
	}
}

// drawField draws the field's box, its border the accent's while it has
// the keyboard, and what is typed.
func (w *window) drawField() {
	r := w.l.Field
	one := max(1, w.l.Radius/7)
	border := uint32(colQuoteLine)
	bw := one
	if w.focus == -1 {
		border, bw = colAccent, 2*one
	}
	w.roundRect(colBG, r.Inset(-one), w.l.Radius+one)
	w.roundRect(border, r, w.l.Radius)
	w.roundRect(colQuoteBG, r.Inset(bw), w.l.Radius-bw)
	w.drawTyped()
}

// drawTyped draws what is typed (or the placeholder) and the cursor:
// only the inside of the field, between its rounded ends.
func (w *window) drawTyped() {
	r, t := w.l.Field, w.l.Typed
	bw := 2 * max(1, w.l.Radius/7)
	w.fill(colQuoteBG, image.Rect(r.Min.X+w.l.Radius, r.Min.Y+bw, r.Max.X-w.l.Radius, r.Max.Y-bw))
	v := w.in.shown(t.Face, w.l.TypedW, w.hidden)
	cw := max(1, w.l.Radius/7) // the cursor's width
	m := t.Face.Metrics()
	top, bottom := t.Y-m.Ascent.Ceil(), t.Y+m.Descent.Ceil()
	if v.SelA < v.SelB {
		w.fill(colSelect, image.Rect(t.X+v.SelA, top, t.X+v.SelB, bottom))
	}
	if len(w.in.r) > 0 {
		t.S, t.Colour = v.S, colText
		w.text(t)
	} else {
		// The placeholder, clear of the cursor.
		p := t
		p.X += 3 * cw
		w.text(p)
	}
	if w.focus == -1 {
		w.fill(colText, image.Rect(t.X+v.Cursor, top, t.X+v.Cursor+cw, bottom))
	}
}

// drawButton draws button i as it is now (hovered, pressed, focused):
// only its own few rectangles and glyphs.
func (w *window) drawButton(i int) {
	r := w.l.Buttons[i]
	ring := max(2, int(math.Round(float64(w.l.Radius)*2/7)))
	w.fill(colBG, r.Inset(-ring-1))
	if i == w.focus {
		w.roundRect(colAccent, r.Inset(-ring), w.l.Radius+ring)
	}
	col := uint32(colButton)
	switch {
	case i == w.pressed && i == w.hover:
		col = colPress
	case i == w.hover:
		col = colHover
	}
	w.roundRect(col, r, w.l.Radius)
	w.text(w.l.Labels[i])
}

// resources are the display's X resources (RESOURCE_MANAGER on the
// root window: Xft.dpi, Xcursor.theme, ...).
func resources(c *xgb.Conn, root xproto.Window) map[string]string {
	res := map[string]string{}
	r, err := xproto.GetProperty(c, false, root, xproto.AtomResourceManager, xproto.AtomString, 0, 1<<16).Reply()
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(r.Value), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			res[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return res
}

// dpiScale is the display's scale: VMCHAMP_POPUP_SCALE if set, else
// Xft.dpi / 96, between 1 and 3 in steps of 1/4.
func dpiScale(res map[string]string) float64 {
	pick := func(v float64) float64 {
		return math.Min(3, math.Max(1, math.Round(v*4)/4))
	}
	if v, err := strconv.ParseFloat(os.Getenv("VMCHAMP_POPUP_SCALE"), 64); err == nil {
		return pick(v)
	}
	if dpi, err := strconv.ParseFloat(res["Xft.dpi"], 64); err == nil {
		return pick(dpi / 96)
	}
	return 1
}

// cursorSize is the size of the display's cursors, as libXcursor takes
// it: XCURSOR_SIZE, Xcursor.size, else from Xft.dpi; else 24 at scale.
func cursorSize(res map[string]string, scale float64) int {
	for _, v := range []string{os.Getenv("XCURSOR_SIZE"), res["Xcursor.size"]} {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return min(n, maxCursorSide)
		}
	}
	if dpi, err := strconv.ParseFloat(res["Xft.dpi"], 64); err == nil && dpi > 0 {
		return min(int(dpi*16/72), maxCursorSide)
	}
	return int(math.Round(24 * scale))
}
