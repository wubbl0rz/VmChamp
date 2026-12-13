package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// trimImage is an image of 24 clusters, written as libkrun would: an L2
// table in cluster 4, then data that is in use but for clusters 6 to 13 and
// 16, which were freed and still hold their bytes.
func trimImage(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "root.qcow2")
	if err := createQcow2(p, "", "", 1<<30); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, bytes.Repeat([]byte{0xaa}, 20*qcow2Cluster)...)
	be := binary.BigEndian
	clear(b[4*qcow2Cluster : 5*qcow2Cluster])
	be.PutUint64(b[3*qcow2Cluster:], 4*qcow2Cluster|1<<63)
	be.PutUint16(b[2*qcow2Cluster+2*4:], 1)
	for c := 5; c < 24; c++ {
		if c >= 6 && c <= 13 || c == 16 {
			continue
		}
		be.PutUint64(b[4*qcow2Cluster+8*c:], uint64(c)*qcow2Cluster|1<<63)
		be.PutUint16(b[2*qcow2Cluster+2*c:], 1)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Freed clusters become holes, and nothing else changes.
func TestTrimDisk(t *testing.T) {
	p := trimImage(t)
	want, _ := os.ReadFile(p)
	before, _ := os.Stat(p)
	for range 2 { // again: nothing left to do
		if err := (krunHV{}).trimDisk(p); err != nil {
			t.Fatal(err)
		}
	}
	for c := range 24 {
		if c >= 6 && c <= 13 || c == 16 {
			clear(want[c*qcow2Cluster : (c+1)*qcow2Cluster])
		}
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, want) {
		t.Error("more or less than the free clusters changed")
	}
	after, _ := os.Stat(p)
	if d := allocated(before) - allocated(after); after.Size() != before.Size() || d != 9*qcow2Cluster {
		t.Errorf("%d bytes given back, want %d; size %d → %d", d, 9*qcow2Cluster, before.Size(), after.Size())
	}

	// A fresh overlay has nothing to give back.
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if free, err := qcow2Free(f); err != nil || !slices.Equal(free, []byteRange{{6 * qcow2Cluster, 8 * qcow2Cluster}, {16 * qcow2Cluster, qcow2Cluster}}) {
		t.Errorf("free %v %v", free, err)
	}
	if err := (krunHV{}).trimDisk(p + ".none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}
}

// An image that contradicts itself, or that has what vmchamp does not know,
// is left as it is.
func TestTrimDiskRefuses(t *testing.T) {
	be := binary.BigEndian
	for name, change := range map[string]func(b []byte){
		"a used cluster counted free":  func(b []byte) { be.PutUint16(b[2*qcow2Cluster+2*20:], 0) },
		"an L2 table counted free":     func(b []byte) { be.PutUint16(b[2*qcow2Cluster+2*4:], 0) },
		"a freed cluster in use":       func(b []byte) { be.PutUint64(b[4*qcow2Cluster+8*99:], 7*qcow2Cluster) },
		"an L2 entry not on a cluster": func(b []byte) { be.PutUint64(b[4*qcow2Cluster:], 5*qcow2Cluster+512) },
		"an L1 entry past the end":     func(b []byte) { be.PutUint64(b[3*qcow2Cluster:], 99*qcow2Cluster) },
		"a huge L1 offset":             func(b []byte) { be.PutUint64(b[40:], 1<<63) },
		"a huge refcount table":        func(b []byte) { be.PutUint32(b[56:], 1<<31) },
		"no refcounts":                 func(b []byte) { be.PutUint64(b[qcow2Cluster:], 0) },
		"a compressed cluster":         func(b []byte) { be.PutUint64(b[4*qcow2Cluster:], 1<<62|5*qcow2Cluster) },
		"a snapshot":                   func(b []byte) { be.PutUint32(b[60:], 1) },
		"an unknown feature":           func(b []byte) { be.PutUint64(b[72:], 1) },
		"other clusters":               func(b []byte) { be.PutUint32(b[20:], 12) },
	} {
		p := trimImage(t)
		b, _ := os.ReadFile(p)
		change(b)
		os.WriteFile(p, b, 0o600)
		if err := (krunHV{}).trimDisk(p); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got, _ := os.ReadFile(p); !bytes.Equal(got, b) {
			t.Errorf("%s: the file changed", name)
		}
	}

	// Data past the end of the file is what a crash leaves: no damage.
	p := trimImage(t)
	b, _ := os.ReadFile(p)
	be.PutUint64(b[4*qcow2Cluster:], 30*qcow2Cluster)
	os.WriteFile(p, b, 0o600)
	if err := (krunHV{}).trimDisk(p); err != nil {
		t.Errorf("data past the end: %v", err)
	}
}
