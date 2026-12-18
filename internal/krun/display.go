package krun

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// The display socket of a vm with a screen (Spec.Display): the helper serves
// it, vmchamp-gpuview shows the screen and sends keys and the pointer back.
// The protocol is in tools/gpuview/krun_display.h (the viewer is C); the
// numbers below are its own, which a test checks.

// Message types (KD_*).
const (
	kdHello   = 1
	kdScanout = 2
	kdUpdate  = 3
	kdDisable = 4
	kdKey     = 32
	kdAbs     = 33
	kdButton  = 34
	kdWheel   = 35
	kdSize    = 36
)

const (
	kdVersion = 1
	kdMsgLen  = 32
	// AbsMax is the largest coordinate of the tablet, on both axes.
	AbsMax = 32767
)

// Buttons of KD_BUTTON (KD_BTN_*).
const (
	BtnLeft = iota
	BtnRight
	BtnMiddle
	BtnSide
	BtnExtra
	btnCount
)

// ShmPrefix starts the names of the frames' shared memory objects (macOS
// allows 31 bytes): ShmPrefix, the pid, a dot, a counter.
const ShmPrefix = "vmchamp-krun."

// MaxScanouts is libkrun's KRUN_MAX_DISPLAYS.
const MaxScanouts = 16

// Display limits of a Spec, in pixels.
const (
	MinDisplayW, MinDisplayH = 640, 480
	MaxDisplayW, MaxDisplayH = 8192, 8192
)

// Display is the vm's screen: one virtio-gpu scanout (2D) of Width x
// Height at boot, a keyboard and a tablet; Socket is the display socket.
type Display struct {
	Socket        string
	Width, Height int
}

type kdMsg struct {
	Type                uint32
	A, B, C, D, E, F, G uint32
}

func (m kdMsg) bytes() []byte {
	b := make([]byte, kdMsgLen)
	for i, v := range []uint32{m.Type, m.A, m.B, m.C, m.D, m.E, m.F, m.G} {
		binary.NativeEndian.PutUint32(b[i*4:], v)
	}
	return b
}

func readMsg(r io.Reader) (kdMsg, error) {
	var b [kdMsgLen]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return kdMsg{}, err
	}
	var v [8]uint32
	for i := range v {
		v[i] = binary.NativeEndian.Uint32(b[i*4:])
	}
	return kdMsg{v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]}, nil
}

// Rect is a part of a scanout.
type Rect struct{ X, Y, W, H uint32 }

// Union is the smallest rect that holds r and o; an empty one is ignored.
func (r Rect) Union(o Rect) Rect {
	if o.W == 0 || o.H == 0 {
		return r
	}
	if r.W == 0 || r.H == 0 {
		return o
	}
	x0, y0 := min(r.X, o.X), min(r.Y, o.Y)
	x1, y1 := max(r.X+r.W, o.X+o.W), max(r.Y+r.H, o.Y+o.H)
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// clip is r inside a w x h frame.
func (r Rect) clip(w, h uint32) Rect {
	if r.X >= w || r.Y >= h {
		return Rect{}
	}
	r.W = min(r.W, w-r.X)
	r.H = min(r.H, h-r.Y)
	return r
}

// Scanout is what the guest shows on one scanout. Gen changes with every
// new frame memory (a configure): the viewer must map Mem anew.
type Scanout struct {
	Gen                  uint64
	On                   bool // configured and not disabled
	W, H, Stride, Format uint32
	Damage               Rect // changed since the last Take
}

// Screen is the gpu side (C, in vmchamp-krun): it collects what the guest
// draws and takes input. Take returns every scanout's state and clears the
// damage. Changed is readable whenever there is something to Take. Mem is a
// new fd of scanout i's frame memory if its Gen is still gen.
type Screen interface {
	Take() [MaxScanouts]Scanout
	Mem(i int, gen uint64) (*os.File, error)
	Changed() *os.File
	Key(code uint16, down bool)
	Abs(x, y uint32)
	Button(b int, down bool)
	Wheel(dy, dx int32)
	Resize(w, h uint32) // the viewer's window; 0 x 0: none
}

// ServeDisplay serves the display socket l until it is closed. Only a peer
// of this process's uid gets in; a new viewer replaces the one before.
func ServeDisplay(l *net.UnixListener, s Screen) error {
	d := &displayServer{screen: s}
	go d.frames()
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if uid, err := peerUID(c); err != nil || uid != os.Getuid() {
			c.Close()
			continue
		}
		d.attach(c)
	}
}

type displayServer struct {
	screen Screen
	mu     sync.Mutex
	conn   *net.UnixConn
	// sent: the Gen of each scanout this viewer has the memory of; 0 none.
	sent [MaxScanouts]uint64
	on   [MaxScanouts]bool
	last [MaxScanouts]Scanout
}

// attach makes c the viewer, closing the one before.
func (d *displayServer) attach(c *net.UnixConn) {
	d.mu.Lock()
	if d.conn != nil {
		d.conn.Close()
	}
	d.conn = c
	d.sent = [MaxScanouts]uint64{}
	d.on = [MaxScanouts]bool{}
	err := d.write(kdMsg{Type: kdHello, A: kdVersion, B: MaxScanouts}, nil)
	if err == nil {
		err = d.sendLocked(d.last, true)
	}
	for i := range d.last {
		d.last[i].Damage = Rect{} // all sent
	}
	if err != nil {
		d.dropLocked(c)
	}
	d.mu.Unlock()
	go d.input(c)
}

// frames sends what changed, whenever the screen says so.
func (d *displayServer) frames() {
	ch := d.screen.Changed()
	var b [64]byte
	for {
		if _, err := ch.Read(b[:]); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			if errors.Is(err, os.ErrClosed) || errors.Is(err, io.EOF) {
				return
			}
		}
		st := d.screen.Take()
		d.mu.Lock()
		// Damage not sent survives in last until a viewer takes it.
		for i := range st {
			st[i].Damage = d.last[i].Damage.Union(st[i].Damage)
			if st[i].Gen != d.last[i].Gen {
				st[i].Damage = Rect{0, 0, st[i].W, st[i].H}
			}
		}
		d.last = st
		if d.conn != nil {
			if err := d.sendLocked(st, false); err != nil {
				d.dropLocked(d.conn)
			}
		}
		if d.conn != nil {
			for i := range d.last {
				d.last[i].Damage = Rect{}
			}
		}
		d.mu.Unlock()
	}
}

// sendLocked tells the viewer what st has that it lacks; all: the whole
// frame of each scanout (a new viewer).
func (d *displayServer) sendLocked(st [MaxScanouts]Scanout, all bool) error {
	for i, s := range st {
		id := uint32(i)
		if !s.On || s.Gen == 0 {
			if d.on[i] {
				d.on[i] = false
				if err := d.write(kdMsg{Type: kdDisable, A: id}, nil); err != nil {
					return err
				}
			}
			continue
		}
		if d.sent[i] != s.Gen {
			f, err := d.screen.Mem(i, s.Gen)
			if err != nil {
				// Configured anew since Take: the next Take has it.
				continue
			}
			m := kdMsg{Type: kdScanout, A: id, B: s.W, C: s.H, D: s.Stride, E: s.Format}
			err = d.write(m, unix.UnixRights(int(f.Fd())))
			f.Close()
			if err != nil {
				return err
			}
			d.sent[i], d.on[i] = s.Gen, true
			continue
		}
		d.on[i] = true
		r := s.Damage
		if all {
			r = Rect{0, 0, s.W, s.H}
		}
		if r = r.clip(s.W, s.H); r.W == 0 || r.H == 0 {
			continue
		}
		if err := d.write(kdMsg{Type: kdUpdate, A: id, B: r.X, C: r.Y, D: r.W, E: r.H}, nil); err != nil {
			return err
		}
	}
	return nil
}

// sendWait bounds a write to the viewer: a viewer that reads nothing must
// not hold up the screen.
const sendWait = 2 * time.Second

func (d *displayServer) write(m kdMsg, oob []byte) error {
	d.conn.SetWriteDeadline(time.Now().Add(sendWait))
	n, _, err := d.conn.WriteMsgUnix(m.bytes(), oob, nil)
	if err == nil && n != kdMsgLen {
		err = io.ErrShortWrite
	}
	return err
}

func (d *displayServer) dropLocked(c *net.UnixConn) {
	c.Close()
	if d.conn == c {
		d.conn = nil
	}
}

// input works through what the viewer c sends until it goes.
func (d *displayServer) input(c *net.UnixConn) {
	defer func() {
		d.mu.Lock()
		d.dropLocked(c)
		d.mu.Unlock()
	}()
	for {
		m, err := readMsg(c)
		if err != nil {
			return
		}
		if err := d.handle(m); err != nil {
			fmt.Fprintln(os.Stderr, "vmchamp-krun: display:", err)
			return
		}
	}
}

// maxKey is the largest evdev key code the keyboard has.
const maxKey = 255

func (d *displayServer) handle(m kdMsg) error {
	s := d.screen
	switch m.Type {
	case kdKey:
		if m.A == 0 || m.A > maxKey || m.B > 1 {
			return fmt.Errorf("bad key %d %d", m.A, m.B)
		}
		s.Key(uint16(m.A), m.B == 1)
	case kdAbs:
		s.Abs(min(m.A, AbsMax), min(m.B, AbsMax))
	case kdButton:
		if m.A >= btnCount || m.B > 1 {
			return fmt.Errorf("bad button %d %d", m.A, m.B)
		}
		s.Button(int(m.A), m.B == 1)
	case kdWheel:
		s.Wheel(int32(m.A), int32(m.B))
	case kdSize:
		w, h := m.A, m.B
		if w != 0 || h != 0 {
			w = min(max(w, MinDisplayW), MaxDisplayW)
			h = min(max(h, MinDisplayH), MaxDisplayH)
		}
		s.Resize(w, h)
	default:
		return fmt.Errorf("unknown message %d", m.Type)
	}
	return nil
}
