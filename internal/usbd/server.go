package usbd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// Server is the daemon: it answers the connections of one user.
type Server struct {
	B Backend
	// UID is the only user whose connections it answers.
	UID int
	// Version is what OpHello says.
	Version string
	// Idle ends Serve after so long without a connection (0: never), so
	// that launchd starts it again only when asked.
	Idle time.Duration
	// Log says what happens (nil: nothing).
	Log func(format string, args ...any)

	mu    sync.Mutex
	conns map[*session]bool
	taken map[uint32]bool // locations captured by any session
	last  time.Time       // when the last connection ended
	ids   int
}

// maxLine bounds a request; maxFDs the descriptors a connection may have
// waiting.
const (
	maxLine = 1 << 16
	maxFDs  = 4
)

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

// Serve answers l's connections until l is closed, or Idle passed with none.
func (s *Server) Serve(l *net.UnixListener) error {
	s.mu.Lock()
	s.conns, s.taken, s.last = map[*session]bool{}, map[uint32]bool{}, time.Now()
	s.mu.Unlock()
	stop, err := s.B.Watch(s.arrived)
	if err != nil {
		return fmt.Errorf("watching USB devices: %w", err)
	}
	defer stop()
	for {
		if s.Idle > 0 {
			l.SetDeadline(time.Now().Add(time.Second))
		}
		c, err := l.AcceptUnix()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				s.mu.Lock()
				idle := len(s.conns) == 0 && time.Since(s.last) >= s.Idle
				s.mu.Unlock()
				if idle {
					return nil
				}
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		uid, err := PeerUID(c)
		if err != nil || uid != s.UID {
			s.logf("refused a connection of uid %d (%v): only uid %d", uid, err, s.UID)
			c.Close()
			continue
		}
		ss := &session{s: s, c: c, held: map[uint32]Captured{}, att: map[int]*attachment{}}
		s.mu.Lock()
		s.conns[ss] = true
		s.mu.Unlock()
		go ss.serve()
	}
}

// arrived captures a device a session claimed as soon as it shows up: a
// board that re-enumerates (into its bootloader, say) is the machine's again
// before a driver of macOS takes it.
func (s *Server) arrived(d Dev) {
	if d.Refusal() != "" {
		return
	}
	s.mu.Lock()
	var who *session
	for ss := range s.conns {
		if ss.claims(d) {
			who = ss
			break
		}
	}
	if who == nil || s.taken[d.Location] {
		s.mu.Unlock()
		return
	}
	s.taken[d.Location] = true
	s.mu.Unlock()
	c, err := s.B.Capture(d.Location)
	if err != nil {
		s.logf("capturing %s at %s: %v", d.Spec(), LocationString(d.Location), err)
		s.release(d.Location)
		return
	}
	if !who.hold(d.Location, c) {
		c.Close()
		s.release(d.Location)
		return
	}
	s.logf("captured %s at %s (claimed)", d.Spec(), LocationString(d.Location))
}

func (s *Server) release(loc uint32) {
	s.mu.Lock()
	delete(s.taken, loc)
	s.mu.Unlock()
}

// session is one connection of vmchamp (a machine's bridge).
type session struct {
	s *Server
	c *net.UnixConn

	mu     sync.Mutex
	specs  []usb.Spec
	held   map[uint32]Captured // captured on arrival, not yet attached
	att    map[int]*attachment
	closed bool
}

type attachment struct {
	Attached
	cancel context.CancelFunc
	done   chan struct{}
}

// claims tells whether d is one of ss's claimed devices.
func (ss *session) claims(d Dev) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return !ss.closed && slices.ContainsFunc(ss.specs, func(sp usb.Spec) bool { return sp.Matches(d.toUSB()) })
}

func (ss *session) hold(loc uint32, c Captured) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return false
	}
	ss.held[loc] = c
	go func() {
		<-c.Gone()
		ss.mu.Lock()
		if ss.held[loc] == c {
			delete(ss.held, loc)
			ss.mu.Unlock()
			c.Close()
			ss.s.release(loc)
			return
		}
		ss.mu.Unlock()
	}()
	return true
}

func (ss *session) serve() {
	defer ss.end()
	r := &msgReader{c: ss.c}
	for {
		line, err := r.line()
		if err != nil {
			return
		}
		var req Request
		var rep Reply
		if err := json.Unmarshal(line, &req); err != nil {
			rep.Err = "bad request"
		} else {
			rep = ss.do(req, r)
		}
		b, _ := json.Marshal(rep)
		if _, err := ss.c.Write(append(b, '\n')); err != nil {
			return
		}
	}
}

func (ss *session) do(req Request, r *msgReader) Reply {
	switch req.Op {
	case OpHello:
		return Reply{Version: ss.s.Version}
	case OpClaim:
		specs, err := parseSpecs(req.Specs)
		if err != nil {
			return Reply{Err: err.Error()}
		}
		ss.mu.Lock()
		ss.specs = specs
		var drop []uint32
		for loc := range ss.held {
			drop = append(drop, loc)
		}
		ss.mu.Unlock()
		// What is held but no longer claimed goes back.
		devs, _ := ss.s.B.Devices()
		for _, loc := range drop {
			i := slices.IndexFunc(devs, func(d Dev) bool { return d.Location == loc })
			if i < 0 || !slices.ContainsFunc(specs, func(sp usb.Spec) bool { return sp.Matches(devs[i].toUSB()) }) {
				ss.unhold(loc)
			}
		}
		return Reply{}
	case OpAttach:
		fd, ok := r.fd()
		if !ok {
			return Reply{Err: "attach: no connection came along"}
		}
		id, err := ss.attach(req, fd)
		if err != nil {
			return Reply{Err: err.Error()}
		}
		return Reply{ID: id}
	case OpDetach:
		ss.detach(req.ID)
		return Reply{}
	case OpList:
		ss.mu.Lock()
		defer ss.mu.Unlock()
		var as []Attached
		for _, a := range ss.att {
			as = append(as, a.Attached)
		}
		slices.SortFunc(as, func(a, b Attached) int { return a.ID - b.ID })
		return Reply{Attached: as}
	}
	return Reply{Err: fmt.Sprintf("unknown op %q", req.Op)}
}

func (ss *session) unhold(loc uint32) {
	ss.mu.Lock()
	c := ss.held[loc]
	delete(ss.held, loc)
	ss.mu.Unlock()
	if c != nil {
		c.Close()
		ss.s.release(loc)
	}
}

// attach captures the device at req.Location, if it is req.Spec's and may be
// captured, and serves it on the connection fd.
func (ss *session) attach(req Request, fd *os.File) (int, error) {
	defer fd.Close()
	sp, err := usb.ParseSpec(req.Spec)
	if err != nil {
		return 0, err
	}
	devs, err := ss.s.B.Devices()
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(devs, func(d Dev) bool { return d.Location == req.Location })
	if i < 0 {
		return 0, fmt.Errorf("no USB device at %s", LocationString(req.Location))
	}
	d := devs[i]
	if !sp.Matches(d.toUSB()) {
		return 0, fmt.Errorf("the device at %s is %s, not %s", LocationString(d.Location), d.Spec(), sp)
	}
	ss.mu.Lock()
	_, isHeld := ss.held[d.Location]
	ss.mu.Unlock()
	// A held device passed the check when it came; captured, it shows no
	// interfaces any more.
	if why := d.Refusal(); why != "" && !isHeld {
		return 0, fmt.Errorf("%s is %s: never passed to a machine", d.Spec(), why)
	}
	conn, err := net.FileConn(fd)
	if err != nil {
		return 0, fmt.Errorf("the connection: %w", err)
	}
	ss.mu.Lock()
	c, held := ss.held[d.Location]
	delete(ss.held, d.Location)
	closed := ss.closed
	ss.mu.Unlock()
	if closed {
		conn.Close()
		return 0, errors.New("closing")
	}
	if !held {
		ss.s.mu.Lock()
		taken := ss.s.taken[d.Location]
		if !taken {
			ss.s.taken[d.Location] = true
		}
		ss.s.mu.Unlock()
		if taken {
			conn.Close()
			return 0, fmt.Errorf("%s is in another machine already", d.Spec())
		}
		if c, err = ss.s.B.Capture(d.Location); err != nil {
			conn.Close()
			ss.s.release(d.Location)
			return 0, fmt.Errorf("capturing %s: %w", d.Spec(), err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ss.s.mu.Lock()
	ss.s.ids++
	id := ss.s.ids
	ss.s.mu.Unlock()
	a := &attachment{Attached: Attached{ID: id, Location: d.Location, Spec: sp.String()}, cancel: cancel, done: make(chan struct{})}
	ss.mu.Lock()
	ss.att[id] = a
	ss.mu.Unlock()
	go func() {
		select {
		case <-c.Gone():
		case <-ctx.Done():
		}
		conn.Close() // ends Serve
	}()
	go func() {
		defer close(a.done)
		err := usbip.Serve(ctx, conn, c)
		cancel()
		conn.Close()
		c.Close()
		ss.s.release(d.Location)
		ss.mu.Lock()
		delete(ss.att, id)
		ss.mu.Unlock()
		ss.s.logf("%s at %s back to macOS (%v)", sp, LocationString(d.Location), err)
	}()
	ss.s.logf("%s at %s attached as %d", sp, LocationString(d.Location), id)
	return id, nil
}

func (ss *session) detach(id int) {
	ss.mu.Lock()
	a := ss.att[id]
	ss.mu.Unlock()
	if a == nil {
		return
	}
	a.cancel()
	<-a.done
}

// end gives every device of the session back.
func (ss *session) end() {
	ss.c.Close()
	ss.mu.Lock()
	ss.closed = true
	var ids []int
	for id := range ss.att {
		ids = append(ids, id)
	}
	var locs []uint32
	for loc := range ss.held {
		locs = append(locs, loc)
	}
	ss.mu.Unlock()
	for _, id := range ids {
		ss.detach(id)
	}
	for _, loc := range locs {
		ss.unhold(loc)
	}
	ss.s.mu.Lock()
	delete(ss.s.conns, ss)
	ss.s.last = time.Now()
	ss.s.mu.Unlock()
}

// msgReader reads newline-ended requests and the descriptors that come
// along (SCM_RIGHTS), at most maxFDs waiting.
type msgReader struct {
	c   *net.UnixConn
	buf []byte
	fds []*os.File
}

func (r *msgReader) line() ([]byte, error) {
	for {
		if i := bytes.IndexByte(r.buf, '\n'); i >= 0 {
			l := r.buf[:i]
			r.buf = r.buf[i+1:]
			return l, nil
		}
		if len(r.buf) > maxLine {
			return nil, errors.New("request too long")
		}
		b := make([]byte, 4096)
		oob := make([]byte, syscall.CmsgSpace(4*maxFDs))
		n, oobn, _, _, err := r.c.ReadMsgUnix(b, oob)
		if oobn > 0 {
			r.takeFDs(oob[:oobn])
		}
		r.buf = append(r.buf, b[:n]...)
		if err != nil {
			return nil, err
		}
		if n == 0 && oobn == 0 {
			return nil, errors.New("closed")
		}
	}
}

func (r *msgReader) takeFDs(oob []byte) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, m := range msgs {
		fds, err := syscall.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			syscall.CloseOnExec(fd)
			if len(r.fds) >= maxFDs {
				syscall.Close(fd)
				continue
			}
			r.fds = append(r.fds, os.NewFile(uintptr(fd), "usbip"))
		}
	}
}

func (r *msgReader) fd() (*os.File, bool) {
	if len(r.fds) == 0 {
		return nil, false
	}
	f := r.fds[0]
	r.fds = r.fds[1:]
	return f, true
}

// toUSB is d as package usb's Device, for Spec.Matches.
func (d Dev) toUSB() usb.Device {
	return usb.Device{Vendor: d.Vendor, Product: d.Product, Serial: d.Serial}
}
