package usbip

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
)

// scsi runs a command on s as the kernel does: the wrapper, the data, the
// status.
func scsi(t *testing.T, s *Stick, cdb, out []byte, in int) ([]byte, byte) {
	t.Helper()
	ctx := context.Background()
	cbw := make([]byte, 31)
	copy(cbw, "USBCtag!")
	binary.LittleEndian.PutUint32(cbw[8:], uint32(max(in, len(out))))
	if in > 0 {
		cbw[12] = 0x80
	}
	cbw[14] = byte(len(cdb))
	copy(cbw[15:], cdb)
	if _, n, err := s.Submit(ctx, Transfer{EP: 2, Out: cbw}); n != 31 || err != nil {
		t.Fatalf("%x: %d %v", cdb, n, err)
	}
	if len(out) > 0 {
		if _, n, err := s.Submit(ctx, Transfer{EP: 2, Out: out}); n != len(out) || err != nil {
			t.Fatalf("%x: data: %d %v", cdb, n, err)
		}
	}
	var got []byte
	if in > 0 {
		b, n, err := s.Submit(ctx, Transfer{EP: 0x81, InLen: in})
		if n != in || err != nil {
			t.Fatalf("%x: data: %d of %d %v", cdb, n, in, err)
		}
		got = b
	}
	csw, n, err := s.Submit(ctx, Transfer{EP: 0x81, InLen: 13})
	if n != 13 || err != nil || string(csw[:8]) != "USBStag!" {
		t.Fatalf("%x: status %q %v", cdb, csw, err)
	}
	return got, csw[12]
}

func TestStick(t *testing.T) {
	s := NewStick(SpeedHigh)
	if b, st := scsi(t, s, []byte{0x25}, nil, 8); st != 0 || binary.BigEndian.Uint32(b) != stickBlocks-1 {
		t.Fatalf("capacity %x, status %d", b, st)
	}
	data := bytes.Repeat([]byte("vmchamp!"), 2*stickBlock/8)
	if _, st := scsi(t, s, []byte{0x2a, 0, 0, 0, 0, 5, 0, 0, 2}, data, 0); st != 0 {
		t.Fatalf("write: status %d", st)
	}
	if b, st := scsi(t, s, []byte{0x28, 0, 0, 0, 0, 5, 0, 0, 2}, nil, len(data)); st != 0 || !bytes.Equal(b, data) {
		t.Fatalf("read: status %d, %.20q", st, b)
	}
	if _, st := scsi(t, s, []byte{0x28, 0, 0, 0, 0xff, 0xff, 0, 0, 1}, nil, 512); st != 1 {
		t.Fatalf("read past the end: status %d", st)
	}
	if b, _ := scsi(t, s, []byte{0x03}, nil, 18); b[2] != 5 {
		t.Fatalf("sense %x", b)
	}
}
