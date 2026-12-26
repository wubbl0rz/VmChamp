package usbip

import (
	"context"
	"encoding/binary"
	"sync"
	"unicode/utf16"
)

// ACM is a USB serial port in software (CDC-ACM, Linux's /dev/ttyACM*)
// that sends back what it gets: the device the tests hand a vm machine,
// where no real one is plugged in. Its ids are pid.codes' test ids.
type ACM struct {
	BusNum, DevNum uint32

	mu     sync.Mutex
	config uint8
	line   [7]byte       // the line coding the host set
	buf    []byte        // what came in and goes out again
	more   chan struct{} // closed and replaced when buf grows
}

// ACM's ids: pid.codes' "test PID" of its open vendor id.
const (
	ACMVendor  = 0x1209
	ACMProduct = 0x0001
	acmSerial  = "VMCHAMP0001"
	acmBufMax  = 1 << 16
)

// NewACM is an ACM at bus 1, device 1.
func NewACM() *ACM {
	return &ACM{BusNum: 1, DevNum: 1, line: [7]byte{0x00, 0xc2, 0x01, 0x00, 0, 0, 8}, more: make(chan struct{})}
}

func (a *ACM) Info() DeviceInfo {
	return DeviceInfo{
		BusNum: a.BusNum, DevNum: a.DevNum, Speed: SpeedFull,
		Vendor: ACMVendor, Product: ACMProduct, BCDDevice: 0x0100,
		Class: 0x02, NumConfigs: 1, NumInterfaces: 2,
	}
}

var acmDevice = []byte{
	18, 1, 0x00, 0x02, 0x02, 0x00, 0x00, 64,
	ACMVendor & 0xff, ACMVendor >> 8, ACMProduct & 0xff, ACMProduct >> 8,
	0x00, 0x01, 1, 2, 3, 1,
}

var acmConfig = func() []byte {
	b := []byte{
		9, 2, 0, 0, 2, 1, 0, 0x80, 50,
		// the communication interface, its notifications on 0x81
		9, 4, 0, 0, 1, 0x02, 0x02, 0x01, 0,
		5, 0x24, 0x00, 0x10, 0x01, // header
		5, 0x24, 0x01, 0x00, 1, // call management
		4, 0x24, 0x02, 0x02, // ACM: line coding and line state
		5, 0x24, 0x06, 0, 1, // union: 0 controls 1
		7, 5, 0x81, 0x03, 8, 0, 16,
		// the data interface: 0x02 out, 0x82 in
		9, 4, 1, 0, 2, 0x0a, 0, 0, 0,
		7, 5, 0x02, 0x02, 64, 0, 0,
		7, 5, 0x82, 0x02, 64, 0, 0,
	}
	binary.LittleEndian.PutUint16(b[2:], uint16(len(b)))
	return b
}()

var acmStrings = []string{"", "vmchamp", "vmchamp test serial", acmSerial}

// stringDesc is string descriptor i of ss (0: the languages).
func stringDesc(ss []string, i int) []byte {
	if i == 0 {
		return []byte{4, 3, 0x09, 0x04}
	}
	u := utf16.Encode([]rune(ss[i]))
	b := []byte{byte(2 + 2*len(u)), 3}
	for _, c := range u {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

func (a *ACM) Submit(ctx context.Context, t Transfer) ([]byte, int, error) {
	switch t.EP {
	case 0, 0x80:
		return a.control(t)
	case 0x02:
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(a.buf)+len(t.Out) > acmBufMax {
			return nil, 0, ErrStall
		}
		a.buf = append(a.buf, t.Out...)
		close(a.more)
		a.more = make(chan struct{})
		return nil, len(t.Out), nil
	case 0x82:
		for {
			a.mu.Lock()
			if len(a.buf) > 0 {
				n := min(len(a.buf), t.InLen)
				out := append([]byte(nil), a.buf[:n]...)
				a.buf = a.buf[n:]
				a.mu.Unlock()
				return out, n, nil
			}
			more := a.more
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-more:
			}
		}
	case 0x81:
		// No line state ever changes: the notification never comes.
		<-ctx.Done()
		return nil, 0, ctx.Err()
	}
	return nil, 0, ErrStall
}

// control answers the standard requests and CDC-ACM's.
func (a *ACM) control(t Transfer) ([]byte, int, error) {
	s := t.Setup
	typ, req := s[0], s[1]
	val := binary.LittleEndian.Uint16(s[2:])
	length := int(binary.LittleEndian.Uint16(s[6:]))
	cut := func(b []byte) ([]byte, int, error) {
		b = b[:min(len(b), length)]
		return b, len(b), nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case typ == 0x80 && req == 6: // GET_DESCRIPTOR
		switch val >> 8 {
		case 1:
			return cut(acmDevice)
		case 2:
			return cut(acmConfig)
		case 3:
			if i := int(val & 0xff); i < len(acmStrings) {
				return cut(stringDesc(acmStrings, i))
			}
		}
	case typ == 0x00 && req == 9: // SET_CONFIGURATION
		if val > 1 {
			break
		}
		a.config = uint8(val)
		return nil, 0, nil
	case typ == 0x80 && req == 8: // GET_CONFIGURATION
		return cut([]byte{a.config})
	case typ&0x9f == 0x80 && req == 0: // GET_STATUS
		return cut([]byte{0, 0})
	case typ == 0x01 && req == 11: // SET_INTERFACE: only alternate 0
		if val == 0 {
			return nil, 0, nil
		}
	case typ == 0x81 && req == 10: // GET_INTERFACE
		return cut([]byte{0})
	case typ&0x9f == 0x00 && (req == 1 || req == 3): // CLEAR_FEATURE, SET_FEATURE
		return nil, 0, nil
	case typ == 0x21 && req == 0x20: // SET_LINE_CODING
		if len(t.Out) == 7 {
			copy(a.line[:], t.Out)
			return nil, 7, nil
		}
	case typ == 0xa1 && req == 0x21: // GET_LINE_CODING
		return cut(a.line[:])
	case typ == 0x21 && (req == 0x22 || req == 0x23): // SET_CONTROL_LINE_STATE, SEND_BREAK
		return nil, 0, nil
	}
	return nil, 0, ErrStall
}
