package guest

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"net"
	"testing"
)

// fakeX is just enough of an X server for the wallpaper: it answers the
// setup and the requests with replies, records the rest, and after
// RandR's SelectInput resizes the screen once (an event), then closes
// the connection once the second background is set.
type fakeX struct {
	w, h       int
	maxReq     uint16 // units of 4 bytes
	seq        uint16
	puts       map[uint32]int // bytes of image data per pixmap
	backs      []uint32       // the root's background pixmaps, in order
	freed      []uint32
	props      int
	clears     int
	randrInput bool
}

const (
	fakeXRoot       = 0x100
	fakeVisual      = 0x21
	fakeRandrOp     = 140
	fakeRandrEvent  = 89
	fakeResized     = 3 // the screen after the event: 3×2
	fakeResizedH    = 2
	fakeFirstAtomID = 300
)

func (f *fakeX) setupReply() []byte {
	vendor := "fake"
	var b []byte
	b = le.AppendUint32(b, 0)          // release
	b = le.AppendUint32(b, 0x0400000)  // id base
	b = le.AppendUint32(b, 0x001fffff) // id mask
	b = le.AppendUint32(b, 0)          // motion buffer
	b = le.AppendUint16(b, uint16(len(vendor)))
	b = le.AppendUint16(b, f.maxReq)
	b = append(b, 1, 1, 0, 0, 32, 32, 8, 255) // screens, formats, LSB, …
	b = append(b, 0, 0, 0, 0)
	b = append(b, vendor...)
	b = append(b, make([]byte, pad4(len(vendor)))...)
	b = append(b, 24, 32, 32, 0, 0, 0, 0, 0) // format: depth 24, 32 bpp
	// The screen.
	b = le.AppendUint32(b, fakeXRoot)
	b = le.AppendUint32(b, 0x20) // colormap
	b = le.AppendUint32(b, 0xffffff)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, uint16(f.w))
	b = le.AppendUint16(b, uint16(f.h))
	b = le.AppendUint16(b, 100)
	b = le.AppendUint16(b, 100)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint32(b, fakeVisual)
	b = append(b, 0, 0, 24, 1) // backing, save-unders, depth 24, 1 depth
	b = append(b, 24, 0)       // depth 24
	b = le.AppendUint16(b, 1)  // 1 visual
	b = append(b, 0, 0, 0, 0)
	b = le.AppendUint32(b, fakeVisual)
	b = append(b, 4, 8) // TrueColor, 8 bits
	b = le.AppendUint16(b, 256)
	b = le.AppendUint32(b, 0xff0000)
	b = le.AppendUint32(b, 0x00ff00)
	b = le.AppendUint32(b, 0x0000ff)
	b = append(b, 0, 0, 0, 0)
	head := []byte{1, 0, 11, 0, 0, 0}
	return append(le.AppendUint16(head, uint16(len(b)/4)), b...)
}

func (f *fakeX) reply(extra ...byte) []byte {
	r := make([]byte, 32)
	r[0] = 1
	le.PutUint16(r[2:], f.seq)
	copy(r[8:], extra)
	return r
}

// serve runs the fake on conn until the test's sequence is done.
func (f *fakeX) serve(t *testing.T, conn net.Conn) {
	defer conn.Close()
	setup := make([]byte, 12)
	if _, err := io.ReadFull(conn, setup); err != nil || setup[0] != 'l' || setup[2] != 11 {
		t.Errorf("setup %q: %v", setup, err)
		return
	}
	conn.Write(f.setupReply())
	atoms := uint32(fakeFirstAtomID)
	for {
		head := make([]byte, 4)
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		body := make([]byte, int(le.Uint16(head[2:]))*4-4)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		f.seq++
		op := head[0]
		switch op {
		case opInternAtom:
			conn.Write(f.reply(le.AppendUint32(nil, atoms)...))
			atoms++
		case 43: // GetInputFocus
			conn.Write(f.reply())
		case opQueryExtension:
			conn.Write(f.reply(1, fakeRandrOp, fakeRandrEvent, 0))
		case opGetGeometry:
			r := f.reply()
			le.PutUint16(r[16:], uint16(f.w))
			le.PutUint16(r[18:], uint16(f.h))
			conn.Write(r)
		case opCreatePixmap, opCreateGC, 60:
		case opPutImage:
			f.puts[le.Uint32(body[0:])] += int(le.Uint16(body[8:])) * int(le.Uint16(body[10:])) * 4
			if len(body) > int(f.maxReq)*4 {
				t.Errorf("PutImage of %d bytes over the maximum %d", len(body), int(f.maxReq)*4)
			}
		case opChangeWindowAttributes:
			if le.Uint32(body[0:]) != fakeXRoot || le.Uint32(body[4:]) != cwBackPixmap {
				t.Errorf("ChangeWindowAttributes % x", body)
			}
			f.backs = append(f.backs, le.Uint32(body[8:]))
		case opChangeProperty:
			f.props++
		case opClearArea:
			f.clears++
		case opFreePixmap:
			f.freed = append(f.freed, le.Uint32(body[0:]))
		case fakeRandrOp:
			switch head[1] {
			case rrQueryVersion:
				conn.Write(f.reply(1, 0, 0, 0, 2, 0, 0, 0))
			case rrSelectInput:
				f.randrInput = true
				// The viewer resizes the screen.
				f.w, f.h = fakeResized, fakeResizedH
				ev := make([]byte, 32)
				ev[0] = fakeRandrEvent
				conn.Write(ev)
			}
		default:
			t.Errorf("unexpected request %d", op)
		}
		if f.clears == 2 && op == 43 {
			return // the second background is set: the desktop ends
		}
	}
}

func TestWallpaperX11(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		for y := range 8 {
			img.Set(x, y, color.RGBA{10, 20, 30, 255})
		}
	}
	client, server := net.Pipe()
	// A tiny maximum request: the 5×4 picture goes in strips.
	f := &fakeX{w: 5, h: 4, maxReq: 12, puts: map[uint32]int{}}
	done := make(chan struct{})
	go func() { f.serve(t, server); close(done) }()
	c := &x11{rw: client, closer: client}
	if err := c.setup(); err != nil {
		t.Fatal(err)
	}
	if c.root != fakeXRoot || c.width != 5 || c.height != 4 || c.bpp != 32 || !c.lsb || c.red != 0xff0000 {
		t.Fatalf("setup read as %+v", c)
	}
	if err := c.wallpaper(img); err != nil {
		t.Fatalf("wallpaper: %v", err)
	}
	<-done
	if len(f.backs) != 2 || f.backs[0] == f.backs[1] {
		t.Fatalf("backgrounds %v, want two pixmaps", f.backs)
	}
	if got := f.puts[f.backs[0]]; got != 5*4*4 {
		t.Errorf("first picture: %d bytes, want %d", got, 5*4*4)
	}
	if got := f.puts[f.backs[1]]; got != fakeResized*fakeResizedH*4 {
		t.Errorf("after the resize: %d bytes, want %d", got, fakeResized*fakeResizedH*4)
	}
	if !bytes.Equal(le.AppendUint32(nil, f.freed[0]), le.AppendUint32(nil, f.backs[0])) || len(f.freed) != 1 {
		t.Errorf("freed %v, want the first pixmap %#x", f.freed, f.backs[0])
	}
	if !f.randrInput || f.props != 4 {
		t.Errorf("randr input %t, %d properties (want 2 per background)", f.randrInput, f.props)
	}
}

// A server that wants authentication is an error that says so.
func TestWallpaperX11Refused(t *testing.T) {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		io.ReadFull(server, make([]byte, 12))
		server.Write([]byte{2, 0, 0, 0, 0, 0, 0, 0})
	}()
	c := &x11{rw: client, closer: client}
	if err := c.setup(); err == nil || !bytes.Contains([]byte(err.Error()), []byte("authentication")) {
		t.Errorf("setup: %v, want it wants authentication", err)
	}
}
