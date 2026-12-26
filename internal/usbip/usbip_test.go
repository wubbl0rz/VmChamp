package usbip

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// guest is the vhci side of a connection, by hand.
type guest struct {
	t   *testing.T
	c   net.Conn
	seq uint32
}

func startServe(t *testing.T, dev Device) (*guest, chan error) {
	t.Helper()
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), a, dev); a.Close() }()
	t.Cleanup(func() { b.Close() })
	b.SetDeadline(time.Now().Add(10 * time.Second))
	return &guest{t: t, c: b}, done
}

func (g *guest) submit(ep uint32, in bool, setup [8]byte, out []byte, length int) uint32 {
	g.seq++
	h := make([]byte, headerSize)
	be.PutUint32(h[0:], cmdSubmit)
	be.PutUint32(h[4:], g.seq)
	be.PutUint32(h[8:], 1<<16|1)
	if in {
		be.PutUint32(h[12:], dirIn)
	}
	be.PutUint32(h[16:], ep)
	be.PutUint32(h[24:], uint32(length))
	copy(h[40:], setup[:])
	if _, err := g.c.Write(append(h, out...)); err != nil {
		g.t.Fatal(err)
	}
	return g.seq
}

func (g *guest) unlink(seq uint32) uint32 {
	g.seq++
	h := make([]byte, headerSize)
	be.PutUint32(h[0:], cmdUnlink)
	be.PutUint32(h[4:], g.seq)
	be.PutUint32(h[20:], seq)
	if _, err := g.c.Write(h); err != nil {
		g.t.Fatal(err)
	}
	return g.seq
}

// ret reads one reply: its header and, for an IN, its data.
func (g *guest) ret(in bool) (header, int32, []byte) {
	g.t.Helper()
	return g.retBy(func(uint32) bool { return in })
}

// retBy is ret where in tells by the seq whether the URB was an IN.
func (g *guest) retBy(isIn func(uint32) bool) (header, int32, []byte) {
	g.t.Helper()
	h, err := readHeader(g.c)
	if err != nil {
		g.t.Fatal(err)
	}
	status := int32(h.Flags) // the first field after the basic header
	if h.Command == retUnlink {
		status = int32(h.UnlinkSeq)
	}
	var data []byte
	if h.Command == retSubmit && isIn(h.Seq) && h.Length > 0 {
		data = make([]byte, h.Length)
		if _, err := io.ReadFull(g.c, data); err != nil {
			g.t.Fatal(err)
		}
	}
	return h, status, data
}

func setupPkt(typ, req byte, val, idx, length uint16) [8]byte {
	var s [8]byte
	s[0], s[1] = typ, req
	binary.LittleEndian.PutUint16(s[2:], val)
	binary.LittleEndian.PutUint16(s[4:], idx)
	binary.LittleEndian.PutUint16(s[6:], length)
	return s
}

func TestImportAndDescriptors(t *testing.T) {
	g, _ := startServe(t, NewACM())
	d, err := Import(g.c)
	if err != nil {
		t.Fatal(err)
	}
	if d.Vendor != ACMVendor || d.Product != ACMProduct || d.Speed != SpeedFull || d.DevID() != 1<<16|1 {
		t.Fatalf("import: %+v", d)
	}
	seq := g.submit(0, true, setupPkt(0x80, 6, 0x0100, 0, 64), nil, 64)
	h, st, data := g.ret(true)
	if h.Command != retSubmit || h.Seq != seq || st != 0 || !bytes.Equal(data, acmDevice) {
		t.Fatalf("device descriptor: %+v %d % x", h, st, data)
	}
	// A short read of the configuration: wLength 9.
	g.submit(0, true, setupPkt(0x80, 6, 0x0200, 0, 9), nil, 9)
	if _, st, data = g.ret(true); st != 0 || len(data) != 9 || int(binary.LittleEndian.Uint16(data[2:])) != len(acmConfig) {
		t.Fatalf("config head: %d % x", st, data)
	}
	g.submit(0, true, setupPkt(0x80, 6, 0x0303, 0x0409, 255), nil, 255)
	if _, st, data = g.ret(true); st != 0 || !bytes.Equal(data, stringDesc(acmStrings, 3)) {
		t.Fatalf("serial: %d % x", st, data)
	}
	// An unknown request stalls.
	g.submit(0, true, setupPkt(0xc0, 0x55, 0, 0, 4), nil, 4)
	if _, st, _ = g.ret(true); st != errEPIPE {
		t.Fatalf("vendor request: status %d, want %d", st, errEPIPE)
	}
}

func TestEchoAndUnlink(t *testing.T) {
	g, done := startServe(t, NewACM())
	if _, err := Import(g.c); err != nil {
		t.Fatal(err)
	}
	// An IN waits for data; the notification endpoint never answers.
	read := g.submit(2, true, [8]byte{}, nil, 64)
	notify := g.submit(1, true, [8]byte{}, nil, 8)
	write := g.submit(2, false, [8]byte{}, []byte("hello"), 5)
	got := map[uint32][]byte{}
	for range 2 {
		h, st, data := g.retBy(func(s uint32) bool { return s == read })
		if st != 0 {
			t.Fatalf("seq %d: status %d", h.Seq, st)
		}
		got[h.Seq] = data
		if h.Seq == write && h.Length != 5 {
			t.Fatalf("write: %d bytes", h.Length)
		}
	}
	if string(got[read]) != "hello" {
		t.Fatalf("echo: %q", got[read])
	}
	un := g.unlink(notify)
	h, st, _ := g.ret(false)
	if h.Command != retUnlink || h.Seq != un || st != errECONNRESET {
		t.Fatalf("unlink: %+v status %d", h, st)
	}
	// Unlinking what is done: status 0.
	un = g.unlink(read)
	if h, st, _ = g.ret(false); h.Command != retUnlink || h.Seq != un || st != 0 {
		t.Fatalf("late unlink: %+v status %d", h, st)
	}
	g.c.Close()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

// TestUnlinkWaiting: a URB that waits behind a blocked one on its
// endpoint is taken back at once (the kernel kills URBs one by one, the
// waiting one first).
func TestUnlinkWaiting(t *testing.T) {
	g, done := startServe(t, NewACM())
	if _, err := Import(g.c); err != nil {
		t.Fatal(err)
	}
	first := g.submit(2, true, [8]byte{}, nil, 64)
	second := g.submit(2, true, [8]byte{}, nil, 64)
	time.Sleep(50 * time.Millisecond) // first runs, second waits
	un := g.unlink(second)
	if h, st, _ := g.ret(false); h.Command != retUnlink || h.Seq != un || st != errECONNRESET {
		t.Fatalf("unlink of the waiting one: %+v status %d", h, st)
	}
	un = g.unlink(first)
	if h, st, _ := g.ret(false); h.Command != retUnlink || h.Seq != un || st != errECONNRESET {
		t.Fatalf("unlink of the running one: %+v status %d", h, st)
	}
	// Nothing else comes for either: the next reply is a new URB's.
	w := g.submit(2, false, [8]byte{}, []byte("x"), 1)
	if h, st, _ := g.ret(false); h.Command != retSubmit || h.Seq != w || st != 0 {
		t.Fatalf("after the unlinks: %+v status %d", h, st)
	}
	g.c.Close()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

func TestBadCommandsEnd(t *testing.T) {
	for name, h := range map[string]func(b []byte){
		"too long":    func(b []byte) { be.PutUint32(b[24:], MaxTransfer+1) },
		"negative":    func(b []byte) { be.PutUint32(b[24:], 0xffffffff) },
		"endpoint":    func(b []byte) { be.PutUint32(b[16:], 16) },
		"command":     func(b []byte) { be.PutUint32(b[0:], 7) },
		"iso packets": func(b []byte) { be.PutUint32(b[32:], maxISOPackets+1) },
	} {
		t.Run(name, func(t *testing.T) {
			g, done := startServe(t, NewACM())
			if _, err := Import(g.c); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, headerSize)
			be.PutUint32(b[0:], cmdSubmit)
			be.PutUint32(b[4:], 1)
			be.PutUint32(b[12:], dirIn)
			be.PutUint32(b[16:], 2)
			h(b)
			g.c.Write(b)
			if err := <-done; err == nil {
				t.Fatal("served on")
			}
		})
	}
}

func TestISORefused(t *testing.T) {
	g, _ := startServe(t, NewACM())
	if _, err := Import(g.c); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, headerSize)
	be.PutUint32(b[0:], cmdSubmit)
	be.PutUint32(b[4:], 9)
	be.PutUint32(b[12:], dirIn)
	be.PutUint32(b[16:], 3)
	be.PutUint32(b[24:], 192)
	be.PutUint32(b[32:], 3)
	g.c.Write(append(b, make([]byte, 3*16)...))
	h, err := readHeader(g.c)
	if err != nil {
		t.Fatal(err)
	}
	if h.Seq != 9 || h.NumPacket != 3 || h.Length != 0 {
		t.Fatalf("iso reply: %+v", h)
	}
	d := make([]byte, 3*16)
	if _, err := io.ReadFull(g.c, d); err != nil {
		t.Fatal(err)
	}
	if int32(be.Uint32(d[12:])) != errEXDEV {
		t.Fatalf("packet status % x", d[:16])
	}
}

func TestImportRefusesBadDevice(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	go func() {
		readOpHeader(a, opReqImport)
		io.CopyN(io.Discard, a, busIDSize)
		bad := DeviceInfo{BusNum: 1, DevNum: 1, Speed: 9}
		a.Write(append(opHeader(opRepImport, 0), bad.marshal()...))
	}()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := Import(b); err == nil || !strings.Contains(err.Error(), "speed") {
		t.Fatalf("import of a bad device: %v", err)
	}
}

func TestVHCIStatus(t *testing.T) {
	in := "hub port sta spd dev      sockfd local_busid\n" +
		"hs  0000 006 002 00010002 000003 1-1\n" +
		"hs  0001 004 000 00000000 000000 0-0\n" +
		"ss  0008 004 000 00000000 000000 0-0\n"
	ps, err := parseVHCIStatus(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if f := freePorts(ps, SpeedFull); len(f) != 1 || f[0] != 1 {
		t.Fatalf("full speed ports %v", f)
	}
	if f := freePorts(ps, SpeedSuper); len(f) != 1 || f[0] != 8 {
		t.Fatalf("super speed ports %v", f)
	}
	if _, err := parseVHCIStatus(strings.NewReader("xx 1 2\n")); err == nil {
		t.Fatal("a bad line read")
	}
	if l := attachLine(1, 0, DeviceInfo{BusNum: 1, DevNum: 2, Speed: SpeedHigh}); l != "1 0 65538 3" {
		t.Fatalf("attach line %q", l)
	}
}
