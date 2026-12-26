package guest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

// clipFetchWait is how long the owner of a copy in the machine may take
// to hand it over; then it is not sent.
var clipFetchWait = 3 * time.Second

// clipChunk is the most bytes one property carries towards a program that
// pastes; more go piece by piece (ICCCM's INCR).
const clipChunk = 64 << 10

// clipStdin and clipStdout are what vmchamp-desktop clipboard speaks
// ClipFrames on (seams for tests).
var (
	clipStdin  io.Reader = os.Stdin
	clipStdout io.Writer = os.Stdout
)

// desktopClipboard is vmchamp-desktop clipboard: the clipboard of the
// desktop on display :DesktopDisplay for the host's viewer, until stdin
// ends (clipwire.go).
func desktopClipboard() error {
	if os.Getenv("XAUTHORITY") == "" {
		// The session's cookie; without one Xorg still takes the user
		// (xhost's si:localuser rule).
		if dir, err := desktopDir(); err == nil {
			if a := filepath.Join(dir, DesktopAuthName); fileExists(a) {
				os.Setenv("XAUTHORITY", a)
			}
		}
	}
	return clipServe(":"+strconv.Itoa(DesktopDisplay), clipStdin, clipStdout)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// clipSend is a paste of ours that goes piece by piece to requestor's
// property (INCR): the next piece once it deleted the last.
type clipSend struct {
	typ  xproto.Atom
	data []byte
	off  int
}

type clipKey struct {
	win  xproto.Window
	prop xproto.Atom
}

// clipServer is the X side of vmchamp-desktop clipboard: it owns the
// CLIPBOARD (and PRIMARY) with the host's text after a ClipPaste, and fetches what
// another program puts there (XFixes tells) as UTF8_STRING for the host.
type clipServer struct {
	c   *xgb.Conn
	win xproto.Window
	out io.Writer
	a   map[string]xproto.Atom

	text    []byte // the host's paste while we own the CLIPBOARD
	primary []byte // and while we own PRIMARY: some terminals paste that with Shift+Insert
	sends   map[clipKey]*clipSend

	fetching, refetch, incr, discard bool
	got                              []byte
	deadline                         <-chan time.Time
}

var clipAtomNames = []string{"CLIPBOARD", "TARGETS", "UTF8_STRING", "TEXT", "text/plain;charset=utf-8", "INCR", "ATOM", "vmchamp-clip"}

func clipServe(display string, in io.Reader, out io.Writer) error {
	c, err := xgb.NewConnDisplay(display)
	if err != nil {
		return fmt.Errorf("clipboard: no desktop on display %s: %w", display, err)
	}
	defer c.Close()
	if err := xfixes.Init(c); err != nil {
		return fmt.Errorf("clipboard: the X server has no XFixes: %w", err)
	}
	if _, err := xfixes.QueryVersion(c, 5, 0).Reply(); err != nil {
		return fmt.Errorf("clipboard: XFixes: %w", err)
	}
	s := &clipServer{c: c, out: out, a: map[string]xproto.Atom{}, sends: map[clipKey]*clipSend{}}
	for _, n := range clipAtomNames {
		r, err := xproto.InternAtom(c, false, uint16(len(n)), n).Reply()
		if err != nil {
			return fmt.Errorf("clipboard: %w", err)
		}
		s.a[n] = r.Atom
	}
	root := xproto.Setup(c).DefaultScreen(c).Root
	if s.win, err = xproto.NewWindowId(c); err != nil {
		return fmt.Errorf("clipboard: %w", err)
	}
	if err := xproto.CreateWindowChecked(c, 0, s.win, root, 0, 0, 1, 1, 0, xproto.WindowClassInputOnly, 0,
		xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange}).Check(); err != nil {
		return fmt.Errorf("clipboard: %w", err)
	}
	if err := xfixes.SelectSelectionInputChecked(c, root, s.a["CLIPBOARD"],
		xfixes.SelectionEventMaskSetSelectionOwner).Check(); err != nil {
		return fmt.Errorf("clipboard: %w", err)
	}

	frames := make(chan ClipFrame)
	ferr := make(chan error, 1)
	go func() {
		for {
			f, err := ReadClipFrame(in)
			if err != nil {
				ferr <- err
				return
			}
			frames <- f
		}
	}()
	events := make(chan xgb.Event)
	xerr := make(chan error, 1)
	go func() {
		for {
			ev, err := c.WaitForEvent()
			if ev == nil && err == nil {
				xerr <- errors.New("clipboard: the desktop ended")
				return
			}
			if ev != nil {
				events <- ev
			}
		}
	}()
	for {
		select {
		case f := <-frames:
			if err := s.frame(f); err != nil {
				return err
			}
		case err := <-ferr:
			if err == io.EOF {
				return nil
			}
			return err
		case ev := <-events:
			if err := s.event(ev); err != nil {
				return err
			}
		case err := <-xerr:
			return err
		case <-s.deadline:
			s.fetchDone(nil)
		}
	}
}

// frame works on a frame from the host: only ClipPaste.
func (s *clipServer) frame(f ClipFrame) error {
	if f.Kind != ClipPaste {
		return fmt.Errorf("clipboard: unexpected frame %q from the host", f.Kind)
	}
	if err := ClipTextOK(f.Data); err != nil {
		return s.reply(ClipFrame{Kind: ClipErr, ID: f.ID, Data: []byte("refused: " + err.Error())})
	}
	s.text = f.Data
	xproto.SetSelectionOwner(s.c, s.win, s.a["CLIPBOARD"], xproto.TimeCurrentTime)
	r, err := xproto.GetSelectionOwner(s.c, s.a["CLIPBOARD"]).Reply()
	if err != nil || r.Owner != s.win {
		s.text = nil
		return s.reply(ClipFrame{Kind: ClipErr, ID: f.ID, Data: []byte("the X server did not give the clipboard")})
	}
	s.primary = f.Data
	xproto.SetSelectionOwner(s.c, s.win, xproto.AtomPrimary, xproto.TimeCurrentTime)
	return s.reply(ClipFrame{Kind: ClipOK, ID: f.ID})
}

func (s *clipServer) reply(f ClipFrame) error {
	if err := WriteClipFrame(s.out, f); err != nil {
		return fmt.Errorf("clipboard: to the host: %w", err)
	}
	return nil
}

func (s *clipServer) event(ev xgb.Event) error {
	switch e := ev.(type) {
	case xfixes.SelectionNotifyEvent:
		// A new owner: another program copied (our own paste is ours).
		if e.Owner == s.win || e.Owner == 0 {
			return nil
		}
		if s.fetching {
			s.refetch = true
			return nil
		}
		s.fetch()
	case xproto.SelectionNotifyEvent:
		if e.Requestor != s.win || !s.fetching || s.incr {
			return nil
		}
		if e.Property == 0 {
			s.fetchDone(nil) // no UTF-8 text there
			return nil
		}
		r, err := xproto.GetProperty(s.c, true, s.win, s.a["vmchamp-clip"], xproto.GetPropertyTypeAny, 0, ClipMax/4+1).Reply()
		if err != nil {
			s.fetchDone(nil)
			return nil
		}
		switch {
		case r.Type == s.a["INCR"]:
			s.incr, s.got = true, nil
		case r.BytesAfter > 0 || r.Type != s.a["UTF8_STRING"]:
			xproto.DeleteProperty(s.c, s.win, s.a["vmchamp-clip"])
			s.fetchDone(nil)
		default:
			s.fetchDone(r.Value)
		}
	case xproto.PropertyNotifyEvent:
		if e.Window == s.win && e.Atom == s.a["vmchamp-clip"] && e.State == xproto.PropertyNewValue && s.incr {
			s.incrPiece()
			return nil
		}
		if e.State == xproto.PropertyDelete {
			s.sendPiece(clipKey{e.Window, e.Atom})
		}
	case xproto.SelectionRequestEvent:
		s.request(e)
	case xproto.SelectionClearEvent:
		switch e.Selection {
		case s.a["CLIPBOARD"]:
			s.text = nil
		case xproto.AtomPrimary:
			s.primary = nil
		}
	}
	return nil
}

// fetch asks the CLIPBOARD's owner for its text into our property.
func (s *clipServer) fetch() {
	s.fetching, s.refetch, s.incr, s.discard, s.got = true, false, false, false, nil
	s.deadline = time.After(clipFetchWait)
	xproto.ConvertSelection(s.c, s.win, s.a["CLIPBOARD"], s.a["UTF8_STRING"], s.a["vmchamp-clip"], xproto.TimeCurrentTime)
}

// incrPiece reads the next piece of an INCR transfer; an empty one ends it.
func (s *clipServer) incrPiece() {
	r, err := xproto.GetProperty(s.c, true, s.win, s.a["vmchamp-clip"], xproto.GetPropertyTypeAny, 0, ClipMax/4+1).Reply()
	if err != nil {
		s.fetchDone(nil)
		return
	}
	if len(r.Value) == 0 {
		if s.discard {
			s.fetchDone(nil)
		} else {
			s.fetchDone(s.got)
		}
		return
	}
	if !s.discard {
		s.got = append(s.got, r.Value...)
		if len(s.got) > ClipMax {
			// Too big: the owner goes on until its end, unused.
			s.discard, s.got = true, nil
		}
	}
}

// fetchDone ends a fetch: text (nil: none) goes to the host, unless the
// owner changed meanwhile, then it starts again.
func (s *clipServer) fetchDone(text []byte) {
	s.fetching, s.incr, s.deadline = false, false, nil
	if s.refetch {
		s.fetch()
		return
	}
	if len(text) == 0 || len(text) > ClipMax || !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
		return
	}
	s.reply(ClipFrame{Kind: ClipCopy, Data: text})
}

// request answers a program that pastes our text.
func (s *clipServer) request(e xproto.SelectionRequestEvent) {
	prop := e.Property
	if prop == 0 {
		prop = e.Target // an old client
	}
	n := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: prop}
	var text []byte
	switch e.Selection {
	case s.a["CLIPBOARD"]:
		text = s.text
	case xproto.AtomPrimary:
		text = s.primary
	}
	ok := text != nil
	if ok {
		switch e.Target {
		case s.a["TARGETS"]:
			var b []byte
			for _, t := range []string{"TARGETS", "UTF8_STRING", "TEXT", "text/plain;charset=utf-8"} {
				b = put32(b, uint32(s.a[t]))
			}
			b = put32(b, uint32(xproto.AtomString))
			xproto.ChangeProperty(s.c, xproto.PropModeReplace, e.Requestor, prop, s.a["ATOM"], 32, uint32(len(b)/4), b)
		case s.a["UTF8_STRING"], s.a["TEXT"], s.a["text/plain;charset=utf-8"]:
			typ := e.Target
			if typ == s.a["TEXT"] {
				typ = s.a["UTF8_STRING"]
			}
			s.give(e.Requestor, prop, typ, text)
		case xproto.AtomString:
			s.give(e.Requestor, prop, xproto.AtomString, latin1(text))
		default:
			ok = false
		}
	}
	if !ok {
		n.Property = 0
	}
	xproto.SendEvent(s.c, false, e.Requestor, 0, string(n.Bytes()))
}

// give puts data into requestor's property, piece by piece (INCR) when it
// is more than clipChunk.
func (s *clipServer) give(req xproto.Window, prop, typ xproto.Atom, data []byte) {
	if len(data) <= clipChunk {
		xproto.ChangeProperty(s.c, xproto.PropModeReplace, req, prop, typ, 8, uint32(len(data)), data)
		return
	}
	xproto.ChangeWindowAttributes(s.c, req, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange})
	s.sends[clipKey{req, prop}] = &clipSend{typ: typ, data: data}
	n := put32(nil, uint32(len(data)))
	xproto.ChangeProperty(s.c, xproto.PropModeReplace, req, prop, s.a["INCR"], 32, 1, n)
}

// sendPiece writes the next piece once the requestor deleted the last;
// an empty piece ends it.
func (s *clipServer) sendPiece(k clipKey) {
	t := s.sends[k]
	if t == nil {
		return
	}
	end := min(t.off+clipChunk, len(t.data))
	piece := t.data[t.off:end]
	t.off = end
	if len(piece) == 0 {
		delete(s.sends, k)
	}
	xproto.ChangeProperty(s.c, xproto.PropModeReplace, k.win, k.prop, t.typ, 8, uint32(len(piece)), piece)
}

// latin1 is the UTF-8 b as Latin-1 (STRING), "?" for what it has not.
func latin1(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, r := range string(b) {
		if r < 256 {
			out = append(out, byte(r))
		} else {
			out = append(out, '?')
		}
	}
	return out
}

// put32 appends v as a 32-bit item of a property (the connection's byte
// order, little endian with xgb).
func put32(b []byte, v uint32) []byte {
	var w [4]byte
	xgb.Put32(w[:], v)
	return append(b, w[:]...)
}
