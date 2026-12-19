package krun

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// boundScreen fails the test on input outside the limits handle promises.
type boundScreen struct{ t *testing.T }

func (s boundScreen) Take() (a [MaxScanouts]Scanout) { return a }
func (s boundScreen) Mem(int, uint64) (f *os.File, err error) {
	return nil, errors.New("none")
}
func (s boundScreen) Changed() *os.File { return nil }
func (s boundScreen) Key(code uint16, down bool) {
	if code == 0 || code > maxKey {
		s.t.Errorf("key %d", code)
	}
}
func (s boundScreen) Abs(x, y uint32) {
	if x > AbsMax || y > AbsMax {
		s.t.Errorf("abs %d %d", x, y)
	}
}
func (s boundScreen) Button(b int, down bool) {
	if b < 0 || b >= btnCount {
		s.t.Errorf("button %d", b)
	}
}
func (s boundScreen) Wheel(dy, dx int32) {}
func (s boundScreen) Resize(w, h uint32) {
	if (w != 0 || h != 0) && (w < MinDisplayW || w > MaxDisplayW || h < MinDisplayH || h > MaxDisplayH) {
		s.t.Errorf("resize %d %d", w, h)
	}
}

// FuzzDisplayInput: whatever a viewer sends, the messages read and are
// handled or refused, never panic, and what reaches the guest is within
// the limits; a rect clipped to a frame stays inside it.
func FuzzDisplayInput(f *testing.F) {
	for _, m := range []kdMsg{{Type: kdKey, A: 30, B: 1}, {Type: kdAbs, A: 100, B: 99999}, {Type: kdButton, A: BtnRight, B: 1},
		{Type: kdWheel, A: 0xffffffff, B: 1}, {Type: kdSize, A: 100, B: 99999}, {Type: kdSize}, {Type: 99}} {
		f.Add(m.bytes())
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		d := &displayServer{screen: boundScreen{t}}
		r := bytes.NewReader(in)
		for {
			m, err := readMsg(r)
			if err != nil {
				break
			}
			if !bytes.Equal(m.bytes(), in[len(in)-r.Len()-kdMsgLen:len(in)-r.Len()]) {
				t.Fatalf("%+v writes back differently", m)
			}
			if d.handle(m) != nil {
				break
			}
			rc := Rect{m.A, m.B, m.C, m.D}.clip(m.E, m.F)
			if rc.W != 0 && rc.H != 0 && (uint64(rc.X)+uint64(rc.W) > uint64(m.E) || uint64(rc.Y)+uint64(rc.H) > uint64(m.F)) {
				t.Fatalf("%+v clipped to %dx%d: %+v", m, m.E, m.F, rc)
			}
		}
	})
}

// ctlConn reads the fuzzer's bytes and keeps what is written.
type ctlConn struct {
	r *bytes.Reader
	w bytes.Buffer
}

func (c *ctlConn) Read(b []byte) (int, error)       { return c.r.Read(b) }
func (c *ctlConn) Write(b []byte) (int, error)      { return c.w.Write(b) }
func (c *ctlConn) Close() error                     { return nil }
func (c *ctlConn) LocalAddr() net.Addr              { return &net.UnixAddr{} }
func (c *ctlConn) RemoteAddr() net.Addr             { return &net.UnixAddr{} }
func (c *ctlConn) SetDeadline(time.Time) error      { return nil }
func (c *ctlConn) SetReadDeadline(time.Time) error  { return nil }
func (c *ctlConn) SetWriteDeadline(time.Time) error { return nil }

// FuzzControl: whatever comes in on the control socket, the answer is
// one JSON reply or nothing, never a panic.
func FuzzControl(f *testing.F) {
	for _, s := range []string{`{"Cmd":"status"}`, `{"Cmd":"stats"}`, `{"Cmd":"powerdown"}`, `{"Cmd":"quit"}`, `{"Cmd":"x"}`, `{`, `[]`} {
		f.Add([]byte(s))
	}
	h := Handler{
		Powerdown: func() error { return errors.New("no") },
		Quit:      func() {},
		Stats:     func() (Stats, error) { return Stats{CPU: time.Second, MemBytes: 1}, nil },
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		c := &ctlConn{r: bytes.NewReader(in)}
		h.serve(c)
		if c.w.Len() == 0 {
			return
		}
		var r reply
		if err := json.Unmarshal(c.w.Bytes(), &r); err != nil {
			t.Fatalf("reply %q: %v", c.w.Bytes(), err)
		}
	})
}
