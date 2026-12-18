package usbip

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// checked is an ACM that checks each transfer Serve hands it.
type checked struct {
	*ACM
	t *testing.T
}

func (c checked) Submit(ctx context.Context, tr Transfer) ([]byte, int, error) {
	ep := tr.EP & 0x7f
	switch {
	case ep > 15, len(tr.Out) > MaxTransfer, tr.InLen < 0, tr.InLen > MaxTransfer,
		(ep == 0) != (tr.Setup != nil), tr.In() && tr.Out != nil:
		c.t.Errorf("transfer %+v", tr)
	}
	return c.ACM.Submit(ctx, tr)
}

// fuzzRW reads the fuzzer's bytes and keeps what is written.
type fuzzRW struct {
	r  *bytes.Reader
	mu sync.Mutex
	w  bytes.Buffer
}

func (f *fuzzRW) Read(b []byte) (int, error) { return f.r.Read(b) }
func (f *fuzzRW) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.Write(b)
}

// FuzzServe: whatever the guest sends, Serve ends without a panic or hang
// once the input does, every transfer it hands the device is within the
// limits, and the import reply comes first.
func FuzzServe(f *testing.F) {
	hello := append(opHeader(opReqImport, 0), make([]byte, busIDSize)...)
	sub := func(seq, ep, dir uint32, setup [8]byte, length uint32, out []byte) []byte {
		h := make([]byte, headerSize)
		be.PutUint32(h[0:], cmdSubmit)
		be.PutUint32(h[4:], seq)
		be.PutUint32(h[8:], 1<<16|1)
		be.PutUint32(h[12:], dir)
		be.PutUint32(h[16:], ep)
		be.PutUint32(h[24:], length)
		copy(h[40:], setup[:])
		return append(h, out...)
	}
	unl := func(seq, which uint32) []byte {
		h := make([]byte, headerSize)
		be.PutUint32(h[0:], cmdUnlink)
		be.PutUint32(h[4:], seq)
		be.PutUint32(h[20:], which)
		return h
	}
	getDesc := [8]byte{0x80, 6, 0, 1, 0, 0, 18, 0}
	f.Add(hello)
	f.Add(bytes.Join([][]byte{hello, sub(1, 0, dirIn, getDesc, 18, nil)}, nil))
	f.Add(bytes.Join([][]byte{hello, sub(1, 2, dirOut, [8]byte{}, 3, []byte("abc")), sub(2, 2, dirIn, [8]byte{}, 64, nil)}, nil))
	f.Add(bytes.Join([][]byte{hello, sub(1, 2, dirIn, [8]byte{}, 64, nil), unl(2, 1), sub(3, 1, dirIn, [8]byte{}, 8, nil), unl(4, 3)}, nil))
	f.Add(bytes.Join([][]byte{hello, sub(1, 3, dirIn, [8]byte{}, 0, nil)}, nil))
	f.Fuzz(func(t *testing.T, in []byte) {
		rw := &fuzzRW{r: bytes.NewReader(in)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			Serve(context.Background(), rw, checked{NewACM(), t})
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("Serve hangs")
		}
		out := rw.w.Bytes()
		if len(out) == 0 {
			return
		}
		st, err := readOpHeader(bytes.NewReader(out), opRepImport)
		if err != nil || st != 0 || len(out) < 8+deviceSize {
			t.Fatalf("import reply %x: %v", out[:min(len(out), 16)], err)
		}
		if (len(out)-8-deviceSize)%4 != 0 {
			t.Fatalf("%d bytes of replies", len(out)-8-deviceSize)
		}
	})
}

// FuzzImport: whatever the host answers, the guest's import reads a
// device that passes check or fails, never panics.
func FuzzImport(f *testing.F) {
	ok := append(opHeader(opRepImport, 0), NewACM().Info().marshal()...)
	f.Add(ok)
	f.Add(opHeader(opRepImport, 1))
	f.Add(ok[:20])
	f.Fuzz(func(t *testing.T, in []byte) {
		rw := &fuzzRW{r: bytes.NewReader(in)}
		d, err := Import(rw)
		if err == nil && d.check() != nil {
			t.Fatalf("%+v", d)
		}
	})
}

// FuzzDeviceInfo: a device record reads back as it was written.
func FuzzDeviceInfo(f *testing.F) {
	f.Add(uint32(1), uint32(1), uint32(SpeedFull), uint16(0x1209), uint16(1), uint16(0x100), uint64(0x0200000102))
	f.Fuzz(func(t *testing.T, bus, dev, speed uint32, ven, prod, bcd uint16, rest uint64) {
		d := DeviceInfo{BusNum: bus, DevNum: dev, Speed: speed, Vendor: ven, Product: prod, BCDDevice: bcd,
			Class: uint8(rest), SubClass: uint8(rest >> 8), Protocol: uint8(rest >> 16),
			ConfigValue: uint8(rest >> 24), NumConfigs: uint8(rest >> 32), NumInterfaces: uint8(rest >> 40)}
		b := d.marshal()
		if len(b) != deviceSize {
			t.Fatalf("%d bytes", len(b))
		}
		if got := unmarshalDevice(b); got != d {
			t.Fatalf("%+v reads back as %+v", d, got)
		}
		if d.check() == nil && !strings.HasPrefix(string(b), "/vmchamp/"+d.BusID()+"\x00") {
			t.Fatalf("path %q", b[:40])
		}
	})
}

// FuzzParseVHCIStatus: a status file parses or fails, never panics; the
// free ports of a speed are free ports of the right hub.
func FuzzParseVHCIStatus(f *testing.F) {
	f.Add("hub port sta spd dev      sockfd local_busid\nhs  0000 004 000 00000000 000000 0-0\nss  0008 006 005 00010002 000003 1-2\n")
	f.Add("prt sta spd dev sockfd local_busid\n")
	f.Add("hs x 4\n")
	f.Fuzz(func(t *testing.T, s string) {
		ps, err := parseVHCIStatus(strings.NewReader(s))
		if err != nil {
			return
		}
		for _, sp := range []uint32{SpeedFull, SpeedSuper} {
			for _, p := range freePorts(ps, sp) {
				found := false
				for _, q := range ps {
					found = found || q.Port == p && q.Free && q.Super == (sp >= SpeedSuper)
				}
				if !found {
					t.Fatalf("port %d is not free", p)
				}
			}
		}
	})
}
