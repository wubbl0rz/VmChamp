package guest

import (
	"strconv"
	"strings"
	"testing"
)

// FuzzDTDRefresh: any EDID bytes and mode give "" or "@HZ" with HZ in
// 1..1000, never a panic.
func FuzzDTDRefresh(f *testing.F) {
	edid := make([]byte, 384)
	// 1280x720 at 74.25 MHz, 370 and 30 blank: 60 Hz.
	d := edid[54:]
	d[0], d[1] = 0x01, 0x1d // 7425 x 10 kHz
	d[2], d[3], d[4] = 0x00, 0x72, 0x51
	d[5], d[6], d[7] = 0xd0, 0x1e, 0x20
	f.Add(edid, "1280x720")
	did := make([]byte, 384)
	did[256], did[261] = 0x70, 0x03
	f.Add(did, "1x1")
	f.Add([]byte{}, "")
	f.Fuzz(func(t *testing.T, b []byte, m string) {
		hz := dtdRefresh(b, m)
		if hz == "" {
			return
		}
		v, err := strconv.ParseFloat(strings.TrimPrefix(hz, "@"), 64)
		if !strings.HasPrefix(hz, "@") || err != nil || v < 1 || v > 1000 {
			t.Fatalf("%q", hz)
		}
	})
}
