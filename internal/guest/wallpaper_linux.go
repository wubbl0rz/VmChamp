package guest

// The X side of the wallpaper: a minimal X11 client of its own, just the
// requests the wallpaper needs (the core protocol, stable since 1987, and
// RandR's SelectInput), no library. It talks to the desktop's X server
// in the machine (Xvnc, which runs without an auth cookie: no auth).

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

// Wallpaper sets the picture in path as the background of the X display
// $DISPLAY (":N", a local one), covering the screen, and sets it again
// whenever the screen is resized (RandR), until the X server ends or
// ctx does.
func Wallpaper(ctx context.Context, path string) error {
	img, err := loadPicture(path)
	if err != nil {
		return err
	}
	c, err := dialX(os.Getenv("DISPLAY"))
	if err != nil {
		return err
	}
	defer c.close()
	// Ending ctx closes the connection: the wait for an event ends, as
	// when the X server goes.
	stop := context.AfterFunc(ctx, c.close)
	defer stop()
	return c.wallpaper(img)
}

// x11 is a connection to an X server, little-endian, one request at a
// time: replies are waited for, events are read in between.
type x11 struct {
	rw     io.ReadWriter
	closer io.Closer
	seq    uint16 // the sequence number of the last request

	idBase, idMask, idNext uint32
	maxRequest             int // bytes
	lsb                    bool
	root                   uint32
	depth                  byte
	bpp                    byte
	red, green, blue       uint32 // the root visual's masks
	width, height          int

	events [][]byte // read while waiting for a reply
}

// dialX connects to the local display name (":20", ":20.0").
func dialX(name string) (*x11, error) {
	num, ok := strings.CutPrefix(name, ":")
	if !ok {
		return nil, fmt.Errorf("DISPLAY %q: want a local display (:N)", name)
	}
	num, _, _ = strings.Cut(num, ".")
	if _, err := strconv.Atoi(num); err != nil {
		return nil, fmt.Errorf("DISPLAY %q: want a local display (:N)", name)
	}
	conn, err := net.Dial("unix", "/tmp/.X11-unix/X"+num)
	if err != nil {
		return nil, err
	}
	c := &x11{rw: conn, closer: conn}
	if err := c.setup(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("X display %s: %w", name, err)
	}
	return c, nil
}

func (c *x11) close() { c.closer.Close() }

var le = binary.LittleEndian

func pad4(n int) int { return (4 - n%4) % 4 }

// setup does the connection setup (no auth) and keeps what the
// wallpaper needs of the server's answer: the first screen.
func (c *x11) setup() error {
	// 'l': little-endian; protocol 11.0; no auth name, no auth data.
	req := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if _, err := c.rw.Write(req); err != nil {
		return err
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(c.rw, head); err != nil {
		return err
	}
	body := make([]byte, int(le.Uint16(head[6:]))*4)
	if _, err := io.ReadFull(c.rw, body); err != nil {
		return err
	}
	if head[0] != 1 {
		reason := ""
		if head[0] == 0 {
			reason = string(body[:min(int(head[1]), len(body))])
		}
		return fmt.Errorf("refused the connection: %s", strings.TrimSpace(cmp.Or(reason, "it wants authentication")))
	}
	return c.parseSetup(body)
}

// errSetup is a setup answer too short or not understood.
var errSetup = errors.New("setup answer not understood")

// parseSetup reads the success answer's body (after its 8 bytes).
func (c *x11) parseSetup(b []byte) error {
	if len(b) < 32 {
		return errSetup
	}
	c.idBase, c.idMask = le.Uint32(b[4:]), le.Uint32(b[8:])
	vendor := int(le.Uint16(b[16:]))
	c.maxRequest = int(le.Uint16(b[18:])) * 4
	screens, formats := int(b[20]), int(b[21])
	c.lsb = b[22] == 0
	o := 32 + vendor + pad4(vendor)
	type format struct{ depth, bpp byte }
	var fs []format
	for range formats {
		if o+8 > len(b) {
			return errSetup
		}
		fs = append(fs, format{b[o], b[o+1]})
		o += 8
	}
	if screens < 1 || o+40 > len(b) {
		return errSetup
	}
	s := b[o:]
	c.root = le.Uint32(s[0:])
	c.width, c.height = int(le.Uint16(s[20:])), int(le.Uint16(s[22:]))
	visual := le.Uint32(s[32:])
	c.depth = s[38]
	depths := int(s[39])
	o += 40
	for range depths {
		if o+8 > len(b) {
			return errSetup
		}
		nv := int(le.Uint16(b[o+2:]))
		o += 8
		for range nv {
			if o+24 > len(b) {
				return errSetup
			}
			if le.Uint32(b[o:]) == visual {
				c.red, c.green, c.blue = le.Uint32(b[o+8:]), le.Uint32(b[o+12:]), le.Uint32(b[o+16:])
			}
			o += 24
		}
	}
	for _, f := range fs {
		if f.depth == c.depth {
			c.bpp = f.bpp
		}
	}
	if c.bpp != 32 || c.red == 0 {
		return fmt.Errorf("root window of depth %d, %d bits per pixel: want TrueColor, 32 bits per pixel", c.depth, c.bpp)
	}
	return nil
}

// newID is a new resource id of the client.
func (c *x11) newID() uint32 {
	c.idNext++
	// The mask's bits from its lowest: ids base | n.
	shift := uint32(0)
	for shift < 32 && c.idMask&(1<<shift) == 0 {
		shift++
	}
	return c.idBase | (c.idNext<<shift)&c.idMask
}

// send writes a request: opcode, the header's data byte, the body
// (padded to 4 bytes here).
func (c *x11) send(opcode, data byte, body []byte) error {
	body = append(body, make([]byte, pad4(len(body)))...)
	req := make([]byte, 4, 4+len(body))
	req[0], req[1] = opcode, data
	le.PutUint16(req[2:], uint16((4+len(body))/4))
	req = append(req, body...)
	if _, err := c.rw.Write(req); err != nil {
		return err
	}
	c.seq++
	return nil
}

// reply sends a request and waits for its reply (32 bytes and more);
// events on the way are kept, an error to it is returned.
func (c *x11) reply(opcode, data byte, body []byte) ([]byte, error) {
	if err := c.send(opcode, data, body); err != nil {
		return nil, err
	}
	want := c.seq
	for {
		p, err := c.read()
		if err != nil {
			return nil, err
		}
		switch {
		case p[0] == 0 && le.Uint16(p[2:]) == want:
			return nil, xError(p)
		case p[0] == 0:
			return nil, xError(p) // an earlier request's
		case p[0] == 1 && le.Uint16(p[2:]) == want:
			return p, nil
		case p[0] != 1:
			c.events = append(c.events, p)
		}
	}
}

// read reads one packet: an error, a reply (with its extra length) or an
// event.
func (c *x11) read() ([]byte, error) {
	p := make([]byte, 32)
	if _, err := io.ReadFull(c.rw, p); err != nil {
		return nil, err
	}
	if p[0] == 1 {
		if extra := int(le.Uint32(p[4:])) * 4; extra > 0 {
			p = append(p, make([]byte, extra)...)
			if _, err := io.ReadFull(c.rw, p[32:]); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

func xError(p []byte) error {
	return fmt.Errorf("X error %d on request %d.%d (resource %#x)", p[1], p[10], le.Uint16(p[8:]), le.Uint32(p[4:]))
}

// sync waits until the server did every request sent so far: errors of
// requests without a reply show here (GetInputFocus as the round trip).
func (c *x11) sync() error {
	_, err := c.reply(43, 0, nil)
	return err
}

// Core opcodes and values.
const (
	opChangeWindowAttributes = 2
	opGetGeometry            = 14
	opInternAtom             = 16
	opChangeProperty         = 18
	opCreatePixmap           = 53
	opFreePixmap             = 54
	opCreateGC               = 55
	opClearArea              = 61
	opPutImage               = 72
	opQueryExtension         = 98

	cwBackPixmap  = 1
	atomPixmap    = 20
	formatZPixmap = 2

	rrQueryVersion     = 0
	rrSelectInput      = 4
	rrScreenChangeMask = 1
)

func (c *x11) internAtom(name string) (uint32, error) {
	b := make([]byte, 4, 4+len(name))
	le.PutUint16(b, uint16(len(name)))
	r, err := c.reply(opInternAtom, 0, append(b, name...))
	if err != nil {
		return 0, err
	}
	return le.Uint32(r[8:]), nil
}

// geometry is the root window's size now.
func (c *x11) geometry() (int, int, error) {
	r, err := c.reply(opGetGeometry, 0, le.AppendUint32(nil, c.root))
	if err != nil {
		return 0, 0, err
	}
	return int(le.Uint16(r[16:])), int(le.Uint16(r[18:])), nil
}

// randr is RandR's major opcode and first event, after asking for its
// version (which it wants before SelectInput); ok false: no RandR.
func (c *x11) randr() (major, event byte, ok bool, err error) {
	name := "RANDR"
	b := make([]byte, 4, 4+len(name))
	le.PutUint16(b, uint16(len(name)))
	r, err := c.reply(opQueryExtension, 0, append(b, name...))
	if err != nil || r[8] == 0 {
		return 0, 0, false, err
	}
	major, event = r[9], r[10]
	v := le.AppendUint32(le.AppendUint32(nil, 1), 2)
	if _, err := c.reply(major, rrQueryVersion, v); err != nil {
		return 0, 0, false, err
	}
	return major, event, true, nil
}

// setBackground draws img covering w×h into a new pixmap, makes it the
// root window's background (and _XROOTPMAP_ID, ESETROOT_PMAP_ID, where
// other programs look for it) and repaints. old (0: none) is freed
// after. It returns the new pixmap.
func (c *x11) setBackground(img image.Image, w, h int, old uint32, atoms [2]uint32) (uint32, error) {
	rs := byteShift(c.red, c.lsb)
	gs := byteShift(c.green, c.lsb)
	bs := byteShift(c.blue, c.lsb)
	if rs < 0 || gs < 0 || bs < 0 {
		return 0, fmt.Errorf("visual masks %#x %#x %#x: not one byte each", c.red, c.green, c.blue)
	}
	pix := coverPixels(img, w, h, uint(rs), uint(gs), uint(bs))
	pm, gc := c.newID(), c.newID()
	b := le.AppendUint32(le.AppendUint32(nil, pm), c.root)
	b = le.AppendUint16(le.AppendUint16(b, uint16(w)), uint16(h))
	if err := c.send(opCreatePixmap, c.depth, b); err != nil {
		return 0, err
	}
	if err := c.send(opCreateGC, 0, le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, gc), pm), 0)); err != nil {
		return 0, err
	}
	// PutImage in strips of rows that fit a request.
	rows := max(1, (c.maxRequest-24)/(w*4))
	for y := 0; y < h; y += rows {
		n := min(rows, h-y)
		b := le.AppendUint32(le.AppendUint32(nil, pm), gc)
		b = le.AppendUint16(le.AppendUint16(b, uint16(w)), uint16(n))
		b = le.AppendUint16(le.AppendUint16(b, 0), uint16(y))
		b = append(b, 0, c.depth, 0, 0)
		b = append(b, pix[y*w*4:(y+n)*w*4]...)
		if err := c.send(opPutImage, formatZPixmap, b); err != nil {
			return 0, err
		}
	}
	// The GC was only for drawing (free: opcode 60).
	if err := c.send(60, 0, le.AppendUint32(nil, gc)); err != nil {
		return 0, err
	}
	b = le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, c.root), cwBackPixmap), pm)
	if err := c.send(opChangeWindowAttributes, 0, b); err != nil {
		return 0, err
	}
	for _, a := range atoms {
		b := le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, c.root), a), atomPixmap)
		b = append(b, 32, 0, 0, 0)
		b = le.AppendUint32(le.AppendUint32(b, 1), pm)
		if err := c.send(opChangeProperty, 0, b); err != nil {
			return 0, err
		}
	}
	// The whole root window repainted (0×0: to its edges).
	if err := c.send(opClearArea, 0, append(le.AppendUint32(nil, c.root), make([]byte, 8)...)); err != nil {
		return 0, err
	}
	if old != 0 {
		if err := c.send(opFreePixmap, 0, le.AppendUint32(nil, old)); err != nil {
			return 0, err
		}
	}
	return pm, c.sync()
}

// wallpaper sets img and keeps it fitted to the screen: on each RandR
// screen change, drawn anew at the new size. It ends when the server
// closes the connection (the desktop stopped): nil then.
func (c *x11) wallpaper(img image.Image) error {
	var atoms [2]uint32
	for i, n := range []string{"_XROOTPMAP_ID", "ESETROOT_PMAP_ID"} {
		a, err := c.internAtom(n)
		if err != nil {
			return err
		}
		atoms[i] = a
	}
	pm, err := c.setBackground(img, c.width, c.height, 0, atoms)
	if err != nil {
		return err
	}
	major, event, ok, err := c.randr()
	if err != nil || !ok {
		return err // no RandR: set once, done
	}
	sel := le.AppendUint16(le.AppendUint16(le.AppendUint32(nil, c.root), rrScreenChangeMask), 0)
	if err := c.send(major, rrSelectInput, sel); err != nil {
		return err
	}
	w, h := c.width, c.height
	for {
		var p []byte
		if len(c.events) > 0 {
			p, c.events = c.events[0], c.events[1:]
		} else if p, err = c.read(); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if p[0] == 0 {
			return xError(p)
		}
		if p[0]&0x7f != event {
			continue
		}
		nw, nh, err := c.geometry()
		if err != nil {
			return err
		}
		if nw == w && nh == h {
			continue
		}
		w, h = nw, nh
		if pm, err = c.setBackground(img, w, h, pm, atoms); err != nil {
			return err
		}
	}
}
