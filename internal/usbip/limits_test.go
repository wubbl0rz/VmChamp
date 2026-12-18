package usbip

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// blockDev never ends a transfer before its ctx does (an interrupt IN that
// gets no data, a bulk OUT the device never takes).
type blockDev struct{}

func (blockDev) Info() DeviceInfo { return DeviceInfo{BusNum: 1, DevNum: 1, Speed: SpeedFull} }
func (blockDev) Submit(ctx context.Context, t Transfer) ([]byte, int, error) {
	<-ctx.Done()
	return nil, 0, ctx.Err()
}

// rawCmd is a CMD_SUBMIT (with length) or CMD_UNLINK (of unlinkSeq).
func rawCmd(command, seq, dir, ep uint32, length int32, unlinkSeq uint32) []byte {
	b := make([]byte, headerSize)
	be := binary.BigEndian
	be.PutUint32(b[0:], command)
	be.PutUint32(b[4:], seq)
	be.PutUint32(b[12:], dir)
	be.PutUint32(b[16:], ep)
	if command == cmdSubmit {
		be.PutUint32(b[24:], uint32(length))
	} else {
		be.PutUint32(b[20:], unlinkSeq)
	}
	return b
}

// serveCancel serves dev on a pipe with a ctx of its own; the guest's end
// drains replies unless keep.
func serveCancel(t *testing.T, dev Device, drain bool) (net.Conn, context.CancelFunc, chan error) {
	t.Helper()
	host, guest := net.Pipe()
	if drain {
		go io.Copy(io.Discard, guest)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, host, dev); host.Close() }()
	t.Cleanup(func() { cancel(); guest.Close() })
	if _, err := guest.Write(append(opHeader(opReqImport, 0), make([]byte, busIDSize)...)); err != nil {
		t.Fatal(err)
	}
	return guest, cancel, done
}

// A guest that fills an endpoint's queue with URBs it unlinked while they
// waited must not stop the reader for good: Serve returns soon after its
// ctx ends (the daemon's detach, which gives the device back).
func TestUnlinkedWaitersDoNotHangServe(t *testing.T) {
	for i := range 20 {
		guest, cancel, done := serveCancel(t, blockDev{}, true)
		guest.Write(rawCmd(cmdSubmit, 1, dirIn, 1, 8, 0)) // runs, blocks
		for i := uint32(0); i < maxPending+100; i++ {
			seq := 10 + 2*i
			guest.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := guest.Write(rawCmd(cmdSubmit, seq, dirIn, 1, 8, 0)); err != nil {
				break
			}
			if _, err := guest.Write(rawCmd(cmdUnlink, seq+1, 0, 0, 0, seq)); err != nil {
				break
			}
		}
		cancel()
		guest.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("run %d: Serve hangs after its ctx ended", i)
		}
	}
}

// seqDev blocks its first IN on endpoint 1 until release closes and
// answers the others with InLen bytes; it records each IN's InLen.
type seqDev struct {
	release chan struct{}
	mu      sync.Mutex
	lens    []int
}

func (d *seqDev) Info() DeviceInfo { return DeviceInfo{BusNum: 1, DevNum: 1, Speed: SpeedFull} }
func (d *seqDev) Submit(ctx context.Context, t Transfer) ([]byte, int, error) {
	d.mu.Lock()
	d.lens = append(d.lens, t.InLen)
	first := len(d.lens) == 1
	d.mu.Unlock()
	if first {
		select {
		case <-d.release:
		case <-ctx.Done():
		}
		return nil, 0, nil
	}
	return make([]byte, t.InLen), t.InLen, nil
}

// A new URB with the seq of one unlinked while it waited is that new URB:
// the stale one does not run in its place.
func TestSeqOfUnlinkedWaiterReused(t *testing.T) {
	dev := &seqDev{release: make(chan struct{})}
	g, done := startServe(t, dev)
	if _, err := Import(g.c); err != nil {
		t.Fatal(err)
	}
	g.c.Write(rawCmd(cmdSubmit, 1, dirIn, 1, 4, 0)) // runs, blocks
	time.Sleep(50 * time.Millisecond)
	g.c.Write(rawCmd(cmdSubmit, 2, dirIn, 1, 8, 0)) // waits
	g.c.Write(rawCmd(cmdUnlink, 3, 0, 0, 0, 2))
	if h, st, _ := g.ret(false); h.Command != retUnlink || h.Seq != 3 || st != errECONNRESET {
		t.Fatalf("unlink: %+v status %d", h, st)
	}
	g.c.Write(rawCmd(cmdSubmit, 2, dirIn, 1, 16, 0)) // seq 2 again, waits
	close(dev.release)
	if h, st, _ := g.ret(false); h.Command != retSubmit || h.Seq != 1 || st != 0 {
		t.Fatalf("first: %+v status %d", h, st)
	}
	if h, st, data := g.ret(true); h.Command != retSubmit || h.Seq != 2 || st != 0 || len(data) != 16 {
		t.Fatalf("seq 2 again: %+v status %d, %d bytes, want 16", h, st, len(data))
	}
	dev.mu.Lock()
	lens := dev.lens
	dev.mu.Unlock()
	if len(lens) != 2 || lens[1] != 16 {
		t.Fatalf("transfers' InLen %v, want [4 16]", lens)
	}
	g.c.Close()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

// outDev holds every OUT until release closes.
type outDev struct{ release chan struct{} }

func (outDev) Info() DeviceInfo { return DeviceInfo{BusNum: 1, DevNum: 1, Speed: SpeedFull} }
func (d outDev) Submit(ctx context.Context, t Transfer) ([]byte, int, error) {
	select {
	case <-d.release:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	return nil, len(t.Out), nil
}

// The OUT data in flight stays within maxOutBytes: the guest's next OUT is
// not read until earlier ones are done.
func TestOutBytesBounded(t *testing.T) {
	dev := outDev{release: make(chan struct{})}
	guest, cancel, done := serveCancel(t, dev, true)
	data := make([]byte, MaxTransfer)
	send := func(seq uint32) error {
		_, err := guest.Write(append(rawCmd(cmdSubmit, seq, 0, 2, MaxTransfer, 0), data...))
		return err
	}
	n := maxOutBytes / MaxTransfer
	guest.SetWriteDeadline(time.Now().Add(5 * time.Second))
	for i := range n {
		if err := send(uint32(i + 1)); err != nil {
			t.Fatalf("OUT %d: %v", i+1, err)
		}
	}
	guest.SetWriteDeadline(time.Time{})
	next := make(chan error, 1)
	go func() { next <- send(uint32(n + 1)) }()
	select {
	case err := <-next:
		t.Fatalf("OUT %d read beyond %d bytes in flight (%v)", n+1, maxOutBytes, err)
	case <-time.After(300 * time.Millisecond):
	}
	close(dev.release) // the device takes them: room again
	select {
	case err := <-next:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("OUT %d not read after the others were done", n+1)
	}
	cancel()
	guest.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Serve hangs after its ctx ended")
	}
}

// A reader that waits for OUT room still ends with the session.
func TestOutWaitEndsWithCtx(t *testing.T) {
	guest, cancel, done := serveCancel(t, blockDev{}, true)
	msg := append(rawCmd(cmdSubmit, 0, 0, 2, MaxTransfer, 0), make([]byte, MaxTransfer)...)
	guest.SetWriteDeadline(time.Now().Add(5 * time.Second))
	for i := range maxOutBytes / MaxTransfer {
		be.PutUint32(msg[4:], uint32(i+1))
		if _, err := guest.Write(msg); err != nil {
			t.Fatal(err)
		}
	}
	guest.SetWriteDeadline(time.Time{})
	be.PutUint32(msg[4:], maxOutBytes/MaxTransfer+1)
	go guest.Write(msg) // read up to its data, then waits for room
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Serve hangs after its ctx ended")
	}
}
