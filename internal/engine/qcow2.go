package engine

// qcow2 overlays, written by vmchamp itself (the embedded QEMU has no
// qemu-img): a vm machine's disk is an empty qcow2 image whose backing
// file is the base disk (root.raw) or a feature layer (itself a qcow2
// image on the base disk), read-only below it. Only what the machine
// writes lands in its own file. The format is QEMU's
// docs/interop/qcow2.txt, version 3: 64 KiB clusters, 16-bit
// refcounts, the header in cluster 0 (with the backing file's format
// and name), the refcount table in 1, its first refcount block in 2,
// the L1 table in 3. QEMU allocates everything after.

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
	// qcow2BackingFmt is the header extension that names the backing
	// file's format.
	qcow2BackingFmt = 0xe2792aca
	// qcow2L2Covers is what one L1 entry (an L2 table) covers: 8192
	// entries of a cluster each, 512 MiB.
	qcow2L2Covers = int64(qcow2Cluster/8) * qcow2Cluster
)

// Formats of a vm disk file.
const (
	FormatRaw   = "raw"
	FormatQcow2 = "qcow2"
)

// qcow2Header is what vmchamp reads of a qcow2 image's header.
type qcow2Header struct {
	Size              int64 // the virtual size, bytes
	Backing           string
	BackingFmt        string
	l1Size            uint32
	l1Offset          int64
	refcountTableSize uint32 // clusters
}

// createQcow2 writes a new, empty qcow2 image at path (replacing one) of
// size bytes on the backing file backing ("": none) of format
// backingFmt. backing is made absolute: QEMU would take a relative one
// as relative to path's dir.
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
		// The extension (padded to 8), the end of the extensions, then
		// the name.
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
	// The refcount table's first entry is the refcount block, which
	// counts the four clusters there are.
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

// growQcow2 gives the qcow2 image path (not open in a QEMU) the virtual
// size size, which must not be smaller than its own. The L1 table grows
// within the clusters it has (createQcow2's one covers 4 TiB); its
// entries past the old end are zeroed first (unallocated), then the
// header takes the new sizes.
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

// qcow2SetSize writes size into path's header as it is: for taking back
// a growQcow2 before anything wrote past the old size.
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

// diskSize is the virtual size of the disk file path of format.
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

// DiskChain is the disk file path and its backing files, the top
// first, each with its format: what a machine's disk is made of.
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

// ChainLink is a disk file of a DiskChain: its virtual size and what it
// takes on disk.
type ChainLink struct {
	Path, Format    string
	Size, Allocated int64
}

// allocated is what the file of fi takes on disk (its blocks: holes do
// not count).
func allocated(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return fi.Size()
}
