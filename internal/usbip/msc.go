package usbip

import (
	"context"
	"encoding/binary"
	"sync"
)

// Stick is a USB stick in software (mass storage, bulk-only, SCSI) with a
// RAM disk, high or super speed: for the tests, as ACM.
type Stick struct {
	BusNum, DevNum uint32

	speed   uint32
	product uint16

	mu     sync.Mutex
	config uint8
	disk   []byte
	in     []byte        // what the next IN transfers read
	csw    []byte        // the status that follows in
	out    []byte        // where the data of an OUT command goes
	left   int           // how much OUT data is still to come
	sense  [2]byte       // sense key and code of the last failure
	more   chan struct{} // closed and replaced when in or csw came
}

// The sticks' products (vendor ACMVendor).
const (
	StickHigh  = 0x0002
	StickSuper = 0x0003

	stickBlock  = 512
	stickBlocks = 16 << 11 // 16 MiB
)

// NewStick is an empty stick of speed SpeedHigh or SpeedSuper.
func NewStick(speed uint32) *Stick {
	s := &Stick{BusNum: 1, DevNum: 1, speed: speed, product: StickHigh, disk: make([]byte, stickBlocks*stickBlock), more: make(chan struct{})}
	if speed >= SpeedSuper {
		s.product = StickSuper
	}
	return s
}

func (s *Stick) Info() DeviceInfo {
	return DeviceInfo{
		BusNum: s.BusNum, DevNum: s.DevNum, Speed: s.speed,
		Vendor: ACMVendor, Product: s.product, BCDDevice: 0x0100,
		NumConfigs: 1, NumInterfaces: 1,
	}
}

var stickStrings = []string{"", "vmchamp", "vmchamp test stick", "VMCHAMP0002"}

func (s *Stick) descriptor(typ, i int) []byte {
	super := s.speed >= SpeedSuper
	switch typ {
	case 1:
		b := []byte{18, 1, 0x00, 0x02, 0, 0, 0, 64, ACMVendor & 0xff, ACMVendor >> 8,
			byte(s.product), byte(s.product >> 8), 0x00, 0x01, 1, 2, 3, 1}
		if super {
			b[3], b[7] = 0x03, 9
		}
		return b
	case 2:
		b := []byte{9, 2, 0, 0, 1, 1, 0, 0x80, 50, 9, 4, 0, 0, 2, 0x08, 0x06, 0x50, 0}
		for _, ep := range []byte{0x81, 0x02} {
			if super {
				b = append(b, 7, 5, ep, 2, 0x00, 0x04, 0, 6, 0x30, 0, 0, 0, 0)
			} else {
				b = append(b, 7, 5, ep, 2, 0x00, 0x02, 0)
			}
		}
		binary.LittleEndian.PutUint16(b[2:], uint16(len(b)))
		return b
	case 3:
		if i < len(stickStrings) {
			return stringDesc(stickStrings, i)
		}
	case 15:
		if super {
			return []byte{5, 15, 22, 0, 2, 7, 16, 2, 0, 0, 0, 0, 10, 16, 3, 0, 0x0e, 0, 1, 10, 0xff, 0x07}
		}
	}
	return nil
}

func (s *Stick) Submit(ctx context.Context, t Transfer) ([]byte, int, error) {
	switch t.EP {
	case 0, 0x80:
		return s.control(t)
	case 0x02:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.left > 0 {
			n := min(len(t.Out), s.left)
			copy(s.out, t.Out[:n])
			s.out = s.out[min(n, len(s.out)):]
			if s.left -= n; s.left == 0 {
				s.ready()
			}
			return nil, len(t.Out), nil
		}
		if len(t.Out) != 31 || string(t.Out[:4]) != "USBC" {
			return nil, 0, ErrStall
		}
		s.command(t.Out)
		return nil, len(t.Out), nil
	case 0x81:
		for {
			s.mu.Lock()
			if s.left == 0 {
				from := &s.in
				if len(s.in) == 0 {
					from = &s.csw
				}
				if n := min(len(*from), t.InLen); n > 0 {
					b := append([]byte(nil), (*from)[:n]...)
					*from = (*from)[n:]
					s.mu.Unlock()
					return b, n, nil
				}
			}
			more := s.more
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-more:
			}
		}
	}
	return nil, 0, ErrStall
}

func (s *Stick) ready() {
	close(s.more)
	s.more = make(chan struct{})
}

// command runs the SCSI command of a command block wrapper. Its data has
// always the length the host asked for (zeros after what there is).
func (s *Stick) command(cbw []byte) {
	want := int(min(binary.LittleEndian.Uint32(cbw[8:]), MaxTransfer))
	in, cdb := cbw[12]&0x80 != 0, cbw[15:31]
	lba, blocks := int(binary.BigEndian.Uint32(cdb[2:])), int(binary.BigEndian.Uint16(cdb[7:]))
	var data []byte
	ok := true
	s.out, s.left = nil, 0
	switch cdb[0] {
	case 0x00, 0x1b, 0x1e, 0x35, 0x2f: // ready?, start/stop, lock, flush, verify
	case 0x03: // REQUEST SENSE
		data = []byte{0x70, 0, s.sense[0], 0, 0, 0, 0, 10, 0, 0, 0, 0, s.sense[1], 0, 0, 0, 0, 0}
		s.sense = [2]byte{}
	case 0x12: // INQUIRY
		if ok = cdb[1]&1 == 0; ok {
			data = append([]byte{0, 0x80, 4, 2, 31, 0, 0, 0}, "vmchamp test stick      1.00"...)
		}
	case 0x1a: // MODE SENSE(6)
		data = []byte{3, 0, 0, 0}
	case 0x25: // READ CAPACITY(10)
		data = binary.BigEndian.AppendUint32(nil, stickBlocks-1)
		data = binary.BigEndian.AppendUint32(data, stickBlock)
	case 0x28, 0x2a: // READ(10), WRITE(10)
		if ok = lba+blocks <= stickBlocks; !ok {
			break
		}
		if b := s.disk[lba*stickBlock : (lba+blocks)*stickBlock]; cdb[0] == 0x28 {
			data = b
		} else {
			s.out = b
		}
	default:
		ok = false
	}
	if !ok {
		s.sense = [2]byte{5, 0x20} // illegal request
	}
	done := len(data)
	s.in = nil
	if in {
		s.in = make([]byte, want)
		done = copy(s.in, data)
	} else {
		s.left, done = want, min(want, len(s.out))
	}
	s.csw = append([]byte("USBS"), cbw[4:8]...)
	s.csw = binary.LittleEndian.AppendUint32(s.csw, uint32(want-done))
	if ok {
		s.csw = append(s.csw, 0)
	} else {
		s.csw = append(s.csw, 1)
	}
	if s.left == 0 {
		s.ready()
	}
}

// control answers the standard requests and mass storage's.
func (s *Stick) control(t Transfer) ([]byte, int, error) {
	r := t.Setup
	typ, req, val := r[0], r[1], binary.LittleEndian.Uint16(r[2:])
	cut := func(b []byte) ([]byte, int, error) {
		b = b[:min(len(b), int(binary.LittleEndian.Uint16(r[6:])))]
		return b, len(b), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case typ == 0x80 && req == 6: // GET_DESCRIPTOR
		if b := s.descriptor(int(val>>8), int(val&0xff)); b != nil {
			return cut(b)
		}
	case typ == 0x00 && req == 9 && val <= 1: // SET_CONFIGURATION
		s.config = uint8(val)
		return nil, 0, nil
	case typ == 0x80 && req == 8: // GET_CONFIGURATION
		return cut([]byte{s.config})
	case typ&0x9f == 0x80 && req == 0: // GET_STATUS
		return cut([]byte{0, 0})
	case typ == 0x01 && req == 11 && val == 0: // SET_INTERFACE
		return nil, 0, nil
	case typ&0x9c == 0x00 && (req == 1 || req == 3), typ == 0 && (req == 48 || req == 49): // features; SET_SEL, SET_ISOCH_DELAY
		return nil, len(t.Out), nil
	case typ == 0xa1 && req == 0xfe: // GET_MAX_LUN
		return cut([]byte{0})
	case typ == 0x21 && req == 0xff: // reset
		s.in, s.csw, s.left = nil, nil, 0
		return nil, 0, nil
	}
	return nil, 0, ErrStall
}
