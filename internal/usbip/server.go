package usbip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Device is a USB device Serve hands out. Submit runs one transfer and may
// block until ctx ends (an unlink, or the connection's end); transfers on one
// endpoint come one after the other, in the order the guest sent them.
type Device interface {
	Info() DeviceInfo
	Submit(ctx context.Context, t Transfer) (in []byte, n int, err error)
}

// Transfer is one URB: on endpoint EP (its address: 0x80 set for IN).
type Transfer struct {
	EP uint8
	// Setup is the control request on endpoint 0, nil on the others.
	Setup *[8]byte
	// Out is what an OUT transfer writes; InLen is how much an IN one reads
	// at most. Submit returns the IN data, or how much of Out it wrote.
	Out   []byte
	InLen int
	// Flags are the kernel's URB transfer flags (URB_SHORT_NOT_OK, …).
	Flags uint32
}

// In tells whether t reads from the device.
func (t Transfer) In() bool { return t.EP&0x80 != 0 }

// Status is an error Submit returns as the URB's status: a negative errno.
type Status int32

func (s Status) Error() string { return fmt.Sprintf("usb status %d", int32(s)) }

// ErrStall: the device stalled the endpoint (or refused the request).
const ErrStall = Status(errEPIPE)

// ErrNoDevice: the device is gone.
const ErrNoDevice = Status(errESHUTDOWN)

// statusOf is err as a URB's status.
func statusOf(err error) int32 {
	var s Status
	switch {
	case err == nil:
		return 0
	case errors.As(err, &s):
		return int32(s)
	case errors.Is(err, context.Canceled):
		return errECONNRESET
	}
	return errEPROTO
}

// maxPending bounds the URBs the guest may have in flight at once, those it
// unlinked while they waited (still in their endpoint's queue) included.
const maxPending = 1024

// maxOutBytes bounds the OUT data of the URBs in flight: beyond it the next
// OUT's data is not read until earlier ones are done.
const maxOutBytes = 64 << 20

// Serve answers the import request on c with dev, then serves dev's URBs
// until c ends, ctx ends or dev is gone. It returns nil when the other end
// closed c.
func Serve(ctx context.Context, c io.ReadWriter, dev Device) error {
	if _, err := readOpHeader(c, opReqImport); err != nil {
		return err
	}
	var busid [busIDSize]byte
	if _, err := io.ReadFull(c, busid[:]); err != nil {
		return fmt.Errorf("usbip: handshake: %w", err)
	}
	info := dev.Info()
	if err := info.check(); err != nil {
		c.Write(opHeader(opRepImport, 1))
		return err
	}
	if _, err := c.Write(append(opHeader(opRepImport, 0), info.marshal()...)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &session{c: c, dev: dev, ctx: ctx, pending: map[uint32]*urb{}, queues: map[uint8]chan *urb{}, drained: make(chan struct{}, 1)}
	err := s.read()
	cancel()
	s.wg.Wait()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// urb is one CMD_SUBMIT in flight.
type urb struct {
	seq    uint32
	t      Transfer
	iso    int // its isochronous packets: refused
	ctx    context.Context
	cancel context.CancelFunc
	// unlink is the CMD_UNLINK's seq that took it back, 0 none.
	unlink uint32
	// running: its worker has it (else it waits behind the URBs before
	// it on its endpoint).
	running bool
	// outBytes is what it holds of the session's maxOutBytes.
	outBytes int
}

type session struct {
	c   io.ReadWriter
	dev Device
	ctx context.Context

	wmu sync.Mutex // one reply at a time on c

	mu      sync.Mutex
	pending map[uint32]*urb
	// stale counts the URBs unlinked while they waited: answered, out of
	// pending, but still in their endpoint's queue.
	stale    int
	outBytes int                 // OUT data held by URBs in flight
	drained  chan struct{}       // a send when outBytes went down
	queues   map[uint8]chan *urb // by endpoint address; 0 for both of endpoint 0
	wg       sync.WaitGroup
}

// read reads commands until c ends.
func (s *session) read() error {
	for {
		h, err := readHeader(s.c)
		if err != nil {
			return err
		}
		switch h.Command {
		case cmdSubmit:
			u, err := s.submit(h)
			if err != nil {
				return err
			}
			if u != nil && !s.queue(u) {
				return s.ctx.Err()
			}
		case cmdUnlink:
			s.unlink(h)
		default:
			return fmt.Errorf("usbip: command %d", h.Command)
		}
	}
}

// submit reads the rest of a CMD_SUBMIT. A URB that is wrong in a way
// the connection survives is answered at once (nil urb).
func (s *session) submit(h header) (*urb, error) {
	if h.Length < 0 || h.Length > MaxTransfer {
		return nil, fmt.Errorf("usbip: transfer of %d bytes", h.Length)
	}
	if h.EP > 15 || h.Dir > dirIn {
		return nil, fmt.Errorf("usbip: endpoint %d direction %d", h.EP, h.Dir)
	}
	iso := 0
	if h.NumPacket > 0 {
		if h.NumPacket > maxISOPackets {
			return nil, fmt.Errorf("usbip: %d isochronous packets", h.NumPacket)
		}
		iso = int(h.NumPacket)
	}
	t := Transfer{EP: uint8(h.EP), Flags: h.Flags}
	held := 0
	if h.Dir == dirIn {
		t.EP |= 0x80
		t.InLen = int(h.Length)
	} else {
		held = int(h.Length)
		if err := s.hold(held); err != nil {
			return nil, err
		}
		t.Out = make([]byte, h.Length)
		if _, err := io.ReadFull(s.c, t.Out); err != nil {
			return nil, err
		}
	}
	if iso > 0 {
		// The packets' descriptors follow an OUT's data (and an IN's
		// header): read and refuse.
		if _, err := io.CopyN(io.Discard, s.c, int64(iso)*16); err != nil {
			return nil, err
		}
	}
	if h.EP == 0 {
		setup := h.Setup
		t.Setup = &setup
		// Endpoint 0's direction is the request's.
		if setup[0]&0x80 != 0 {
			t.EP = 0x80
			t.InLen = int(h.Length)
			t.Out = nil
		} else {
			t.EP = 0
		}
	}
	s.mu.Lock()
	n := len(s.pending) + s.stale
	_, dup := s.pending[h.Seq]
	s.mu.Unlock()
	if n >= maxPending || dup {
		return nil, fmt.Errorf("usbip: %d URBs in flight (seq %d again: %t)", n, h.Seq, dup)
	}
	u := &urb{seq: h.Seq, t: t, iso: iso, outBytes: held}
	u.ctx, u.cancel = context.WithCancel(s.ctx)
	return u, nil
}

// hold waits until n more bytes of OUT data fit into maxOutBytes and
// takes them; an error when the session ends first.
func (s *session) hold(n int) error {
	for {
		s.mu.Lock()
		if s.outBytes == 0 || s.outBytes+n <= maxOutBytes {
			s.outBytes += n
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		select {
		case <-s.drained:
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
}

// drop gives back what u holds of maxOutBytes; s.mu is held.
func (s *session) drop(u *urb) {
	if u.outBytes == 0 {
		return
	}
	s.outBytes -= u.outBytes
	u.outBytes = 0
	select {
	case s.drained <- struct{}{}:
	default:
	}
}

// queue runs u after the URBs before it on the same endpoint; false when
// the session ended first.
func (s *session) queue(u *urb) bool {
	key := u.t.EP
	if key&0x7f == 0 {
		key = 0
	}
	s.mu.Lock()
	s.pending[u.seq] = u
	q, ok := s.queues[key]
	if !ok {
		q = make(chan *urb, maxPending)
		s.queues[key] = q
		s.wg.Add(1)
		go s.work(q)
	}
	s.mu.Unlock()
	select {
	case q <- u:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// work runs one endpoint's URBs in order.
func (s *session) work(q chan *urb) {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case u := <-q:
			s.run(u)
		}
	}
}

func (s *session) run(u *urb) {
	s.mu.Lock()
	if s.pending[u.seq] != u {
		// Unlinked while it waited: answered already (its seq may be
		// a newer URB's by now).
		s.stale--
		s.mu.Unlock()
		return
	}
	u.running = true
	s.mu.Unlock()
	var in []byte
	var n int
	var err error
	switch {
	case u.ctx.Err() != nil:
		err = u.ctx.Err()
	case u.iso > 0:
		err = Status(errEXDEV)
	default:
		in, n, err = s.dev.Submit(u.ctx, u.t)
	}
	u.cancel()
	s.mu.Lock()
	delete(s.pending, u.seq)
	s.drop(u)
	unlink := u.unlink
	s.mu.Unlock()
	if unlink != 0 {
		s.reply(retUnlinkHeader(unlink, errECONNRESET))
		return
	}
	status := statusOf(err)
	var data []byte
	if u.t.In() {
		if len(in) > u.t.InLen {
			in, status = in[:u.t.InLen], errEOVERFLOW
		}
		data, n = in, len(in)
	} else if n < 0 || n > len(u.t.Out) {
		n = 0
	}
	if u.iso > 0 {
		s.reply(isoReply(u.seq, u.iso))
		return
	}
	s.reply(retSubmitHeader(u.seq, status, n), data)
}

// isoStatus is each refused isochronous packet's status.
var isoStatus = int32(errEXDEV)

// isoReply refuses an isochronous URB: every packet failed, none moved.
func isoReply(seq uint32, n int) []byte {
	h := retSubmitHeader(seq, 0, 0)
	be.PutUint32(h[32:], uint32(n)) // number_of_packets
	be.PutUint32(h[36:], uint32(n)) // error_count
	d := make([]byte, 16*n)
	for i := range n {
		be.PutUint32(d[16*i+12:], uint32(isoStatus))
	}
	return append(h, d...)
}

// unlink takes back a URB in flight: it ends with RET_UNLINK instead of
// RET_SUBMIT. One that is done already gets a RET_UNLINK with status 0.
// One that waits behind others on its endpoint is answered at once: the
// guest's kernel takes back URBs one by one and waits for each
// (usb_kill_urb), so one that waited for the URB before it, which the
// kernel takes back next, would never be answered.
func (s *session) unlink(h header) {
	s.mu.Lock()
	u, ok := s.pending[h.UnlinkSeq]
	waiting := ok && !u.running
	if ok && u.unlink == 0 && h.Seq != 0 {
		u.unlink = h.Seq
		u.cancel()
		if waiting {
			delete(s.pending, u.seq)
			s.stale++
			s.drop(u)
			u.t.Out = nil
		}
	}
	s.mu.Unlock()
	switch {
	case !ok:
		s.reply(retUnlinkHeader(h.Seq, 0))
	case waiting:
		s.reply(retUnlinkHeader(h.Seq, errECONNRESET))
	}
}

// reply writes one reply; a failed write ends the session.
func (s *session) reply(parts ...[]byte) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		if _, err := s.c.Write(p); err != nil {
			if c, ok := s.c.(io.Closer); ok {
				c.Close()
			}
			return
		}
	}
}
