package engine

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A header whose L1 or refcount table is larger than QEMU allows is
// damage: no table of up to the file's size is allocated for it.
func TestQcow2FreeTableLimits(t *testing.T) {
	for name, set := range map[string]func(h []byte){
		"L1":       func(h []byte) { binary.BigEndian.PutUint32(h[36:], qcow2MaxL1+1) },
		"refcount": func(h []byte) { binary.BigEndian.PutUint32(h[56:], qcow2MaxRefTable/(qcow2Cluster/8)+1) },
	} {
		p := filepath.Join(t.TempDir(), "root.qcow2")
		if err := createQcow2(p, "", "", 1<<30); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		h := make([]byte, qcow2HeaderLen)
		if _, err := f.ReadAt(h, 0); err != nil {
			t.Fatal(err)
		}
		set(h)
		if _, err := f.WriteAt(h, 0); err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(256 << 20); err != nil { // sparse: room for either table
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err = qcow2Free(f)
		runtime.ReadMemStats(&after)
		if !errors.Is(err, errQcow2Tables) {
			t.Errorf("%s table too large: %v", name, err)
		}
		if n := after.TotalAlloc - before.TotalAlloc; n > 4<<20 {
			t.Errorf("%s table too large: %d bytes allocated", name, n)
		}
	}
}
