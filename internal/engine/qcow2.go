package engine

// qcow2 overlays written by vmchamp itself, as the embedded QEMU has no
// qemu-img. A machine's disk is an empty overlay on the base disk or a
// feature layer. Format: QEMU docs/interop/qcow2.txt v3, 64 KiB clusters,
// 16-bit refcounts; header in cluster 0, refcount table in 1, its block in
// 2, L1 in 3; QEMU allocates the rest.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const (
	qcow2Magic       = 0x514649fb // "QFI\xfb"
	qcow2ClusterBits = 16
	qcow2Cluster     = 1 << qcow2ClusterBits
	qcow2HeaderLen   = 104
	// qcow2BackingFmt is the header extension naming the backing format.
	qcow2BackingFmt = 0xe2792aca
	// qcow2L2Covers is what one L2 table covers: 8192 clusters, 512 MiB.
	qcow2L2Covers = int64(qcow2Cluster/8) * qcow2Cluster
)

// Formats of a vm disk file.
const (
	FormatRaw   = "raw"
	FormatQcow2 = "qcow2"
)

// qcow2Header is the part of a qcow2 header vmchamp reads.
type qcow2Header struct {
	Size              int64 // the virtual size, bytes
	Backing           string
	BackingFmt        string
	l1Size            uint32
	l1Offset          int64
	refcountTableSize uint32 // clusters
}

// createQcow2 writes an empty qcow2 image at path over backing ("": none).
// backing is made absolute: QEMU resolves a relative one against path's dir.
func createQcow2(path, backing, backingFmt string, size int64) error {
	if size <= 0 || size%512 != 0 {
		return fmt.Errorf("qcow2 %s: size %d: want a positive multiple of 512", path, size)
	}
	if backing != "" {
		abs, err := filepath.Abs(backing)
		if err != nil {
			return err
		}
		backing = abs
	}
	l1 := (size + qcow2L2Covers - 1) / qcow2L2Covers
	if l1*8 > qcow2Cluster {
		return fmt.Errorf("qcow2 %s: %d GiB is more than one L1 cluster covers (4 TiB)", path, size>>30)
	}
	img := make([]byte, 4*qcow2Cluster)
	be := binary.BigEndian
	be.PutUint32(img[0:], qcow2Magic)
	be.PutUint32(img[4:], 3) // version
	be.PutUint32(img[20:], qcow2ClusterBits)
	be.PutUint64(img[24:], uint64(size))
	be.PutUint32(img[36:], uint32(l1))
	be.PutUint64(img[40:], 3*qcow2Cluster) // L1 table
	be.PutUint64(img[48:], 1*qcow2Cluster) // refcount table
	be.PutUint32(img[56:], 1)              // its clusters
	be.PutUint32(img[96:], 4)              // refcount order: 16 bits
	be.PutUint32(img[100:], qcow2HeaderLen)
	off := qcow2HeaderLen
	if backing != "" {
		// The extension (padded to 8), the end marker, then the name.
		be.PutUint32(img[off:], qcow2BackingFmt)
		be.PutUint32(img[off+4:], uint32(len(backingFmt)))
		copy(img[off+8:], backingFmt)
		off += 8 + (len(backingFmt)+7)/8*8
	}
	off += 8 // the end extension: type 0, length 0
	if backing != "" {
		if off+len(backing) > qcow2Cluster {
			return fmt.Errorf("qcow2 %s: backing file name too long", path)
		}
		be.PutUint64(img[8:], uint64(off))
		be.PutUint32(img[16:], uint32(len(backing)))
		copy(img[off:], backing)
	}
	// The refcount table points at the block counting the four clusters.
	be.PutUint64(img[qcow2Cluster:], 2*qcow2Cluster)
	for c := range 4 {
		be.PutUint16(img[2*qcow2Cluster+2*c:], 1)
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := f.Write(img); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readQcow2 reads the header of the qcow2 image path.
func readQcow2(path string) (qcow2Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return qcow2Header{}, err
	}
	defer f.Close()
	b := make([]byte, qcow2Cluster)
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return qcow2Header{}, fmt.Errorf("qcow2 %s: %w", path, err)
	}
	b = b[:n]
	be := binary.BigEndian
	if n < qcow2HeaderLen || be.Uint32(b) != qcow2Magic {
		return qcow2Header{}, fmt.Errorf("%s is no qcow2 image", path)
	}
	if v := be.Uint32(b[4:]); v != 3 {
		return qcow2Header{}, fmt.Errorf("qcow2 %s: version %d, want 3", path, v)
	}
	if cb := be.Uint32(b[20:]); cb != qcow2ClusterBits {
		return qcow2Header{}, fmt.Errorf("qcow2 %s: clusters of 2^%d bytes, want 2^%d", path, cb, qcow2ClusterBits)
	}
	h := qcow2Header{
		Size:              int64(be.Uint64(b[24:])),
		l1Size:            be.Uint32(b[36:]),
		l1Offset:          int64(be.Uint64(b[40:])),
		refcountTableSize: be.Uint32(b[56:]),
	}
	if bo, bs := int(be.Uint64(b[8:])), int(be.Uint32(b[16:])); bo != 0 {
		if bo+bs > n {
			return qcow2Header{}, fmt.Errorf("qcow2 %s: the backing file name is out of the first cluster", path)
		}
		h.Backing = string(b[bo : bo+bs])
	}
	// The header extensions.
	for off := int(be.Uint32(b[100:])); off+8 <= n; {
		typ, l := be.Uint32(b[off:]), int(be.Uint32(b[off+4:]))
		if typ == 0 || off+8+l > n {
			break
		}
		if typ == qcow2BackingFmt {
			h.BackingFmt = string(b[off+8 : off+8+l])
		}
		off += 8 + (l+7)/8*8
	}
	return h, nil
}

// growQcow2 grows path (not open in QEMU) to size. The L1 table grows within
// its clusters (4 TiB): new entries are zeroed before the header changes.
func growQcow2(path string, size int64) error {
	h, err := readQcow2(path)
	if err != nil {
		return err
	}
	if size < h.Size {
		return fmt.Errorf("qcow2 %s: shrinking %d → %d bytes", path, h.Size, size)
	}
	if size == h.Size {
		return nil
	}
	if size%512 != 0 {
		return fmt.Errorf("qcow2 %s: size %d: want a multiple of 512", path, size)
	}
	need := (size + qcow2L2Covers - 1) / qcow2L2Covers
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	be := binary.BigEndian
	if need > int64(h.l1Size) {
		clusters := (int64(h.l1Size)*8 + qcow2Cluster - 1) / qcow2Cluster
		if need*8 > clusters*qcow2Cluster {
			return fmt.Errorf("qcow2 %s: %d GiB is more than its L1 table covers", path, size>>30)
		}
		zero := make([]byte, (need-int64(h.l1Size))*8)
		if _, err := f.WriteAt(zero, h.l1Offset+int64(h.l1Size)*8); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		var b [4]byte
		be.PutUint32(b[:], uint32(need))
		if _, err := f.WriteAt(b[:], 36); err != nil {
			return err
		}
	}
	var b [8]byte
	be.PutUint64(b[:], uint64(size))
	if _, err := f.WriteAt(b[:], 24); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

// qcow2SetSize writes size into path's header, to undo a growQcow2 before use.
func qcow2SetSize(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(size))
	if _, err := f.WriteAt(b[:], 24); err != nil {
		return err
	}
	return f.Close()
}

// diskSize is the virtual size of a disk file.
func diskSize(path, format string) (int64, error) {
	if format == FormatQcow2 {
		h, err := readQcow2(path)
		return h.Size, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// DiskChain is path and its backing files, top first.
func DiskChain(path string) ([]ChainLink, error) {
	var chain []ChainLink
	format := FormatQcow2
	if filepath.Ext(path) == ".raw" {
		format = FormatRaw
	}
	for range 8 {
		l := ChainLink{Path: path, Format: format}
		var st os.FileInfo
		st, err := os.Stat(path)
		if err != nil {
			return chain, err
		}
		l.Allocated = allocated(st)
		if format != FormatQcow2 {
			l.Size = st.Size()
			return append(chain, l), nil
		}
		h, err := readQcow2(path)
		if err != nil {
			return chain, err
		}
		l.Size = h.Size
		chain = append(chain, l)
		if h.Backing == "" {
			return chain, nil
		}
		path, format = h.Backing, h.BackingFmt
	}
	return chain, errors.New("backing chain too long")
}

// ChainLink is a disk file of a DiskChain.
type ChainLink struct {
	Path, Format    string
	Size, Allocated int64
}

// allocated is what fi takes on disk, holes excluded.
func allocated(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return fi.Size()
}
