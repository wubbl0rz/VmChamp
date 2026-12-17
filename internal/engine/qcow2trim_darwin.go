package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// trimDisk gives the Mac back the space that the guest freed in the qcow2
// path, which no vm may have open. Our libkrun makes holes of the clusters
// a guest discard frees as it runs (patches/imago in tools/vmassets-darwin,
// as QEMU does); this catches the rest: clusters freed otherwise (a copy on
// write, old tables) and what a vm stopped hard left. That it did not work
// takes nothing from a machine but space, so callers go on after an error.
func (krunHV) trimDisk(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	free, err := qcow2Free(f)
	if err != nil {
		return fmt.Errorf("qcow2 %s: %w", path, err)
	}
	synced := false
	for _, r := range free {
		// Holes already: nothing to write, as at most starts.
		if at, err := unix.Seek(int(f.Fd()), r.off, unix.SEEK_DATA); errors.Is(err, unix.ENXIO) || err == nil && at >= r.off+r.len {
			continue
		}
		if !synced {
			// The tables read may be in memory only: after a power cut
			// older ones could still use what becomes a hole now.
			if err := f.Sync(); err != nil {
				return err
			}
			synced = true
		}
		// F_PUNCHHOLE takes an fpunchhole_t: flags, a reserved int, offset
		// and length, as Fstore_t begins.
		if err := unix.FcntlFstore(f.Fd(), unix.F_PUNCHHOLE, &unix.Fstore_t{Offset: r.off, Length: r.len}); err != nil {
			return &os.PathError{Op: "punchhole", Path: path, Err: err}
		}
	}
	return nil
}

// byteRange is a part of a file.
type byteRange struct{ off, len int64 }

// errQcow2Tables: the tables contradict each other; leave the file alone.
var errQcow2Tables = errors.New("its tables are damaged")

// qcow2Free is the clusters of the image f that nothing uses, joined. They
// are those with refcount 0; a table that points at one all the same is
// damage, and an error. So is what vmchamp and libkrun do not write: snapshots,
// compressed clusters, incompatible features.
func qcow2Free(f *os.File) ([]byteRange, error) {
	be := binary.BigEndian
	h := make([]byte, qcow2HeaderLen)
	if _, err := f.ReadAt(h, 0); err != nil {
		return nil, err
	}
	if be.Uint32(h) != qcow2Magic || be.Uint32(h[4:]) != 3 || be.Uint32(h[20:]) != qcow2ClusterBits {
		return nil, errors.New("not an image of vmchamp's")
	}
	if be.Uint32(h[32:]) != 0 || be.Uint32(h[60:]) != 0 || be.Uint64(h[72:]) != 0 || be.Uint32(h[96:]) != 4 {
		return nil, errors.New("encrypted, with snapshots or features vmchamp does not know")
	}
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Whole clusters only; the last may be cut short.
	clusters := (fi.Size() + qcow2Cluster - 1) / qcow2Cluster
	used, counted := make([]bool, clusters), make([]bool, clusters)

	// table reads n entries at off and marks its clusters as used.
	table := func(off uint64, n int64) ([]byte, error) {
		if off%qcow2Cluster != 0 || off >= uint64(fi.Size()) || n > clusters*qcow2Cluster/8 {
			return nil, errQcow2Tables
		}
		for c := int64(off) / qcow2Cluster; c < clusters && c*qcow2Cluster < int64(off)+n*8; c++ {
			used[c] = true
		}
		b := make([]byte, n*8)
		// What is past the end of the file is zero.
		if _, err := f.ReadAt(b, int64(off)); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return b, nil
	}
	const (
		perTable = qcow2Cluster / 8
		perBlock = qcow2Cluster / 2
		offMask  = 0x00fffffffffffe00 // of an L1 or L2 entry
	)
	l1, err := table(be.Uint64(h[40:]), int64(be.Uint32(h[36:])))
	if err != nil {
		return nil, err
	}
	for ; len(l1) > 0; l1 = l1[8:] {
		off := be.Uint64(l1) & offMask
		if off == 0 {
			continue
		}
		l2, err := table(off, perTable)
		if err != nil {
			return nil, err
		}
		for ; len(l2) > 0; l2 = l2[8:] {
			e := be.Uint64(l2)
			if e&(1<<62) != 0 {
				return nil, errors.New("it has compressed clusters")
			}
			if off := e & offMask; off != 0 {
				if off%qcow2Cluster != 0 {
					return nil, errQcow2Tables
				}
				if c := int64(off / qcow2Cluster); c < clusters {
					used[c] = true
				}
			}
		}
	}
	rt, err := table(be.Uint64(h[48:]), int64(be.Uint32(h[56:]))*perTable)
	if err != nil {
		return nil, err
	}
	for first := int64(0); len(rt) > 0 && first < clusters; first, rt = first+perBlock, rt[8:] {
		off := be.Uint64(rt)
		if off == 0 {
			continue
		}
		b, err := table(off, perTable)
		if err != nil {
			return nil, err
		}
		for i := int64(0); i < perBlock && first+i < clusters; i++ {
			counted[first+i] = be.Uint16(b[2*i:]) != 0
		}
	}
	used[0] = true // the header

	var free []byteRange
	for c := range clusters {
		switch {
		case counted[c]:
		case used[c]:
			return nil, errQcow2Tables
		case (c+1)*qcow2Cluster > fi.Size():
		case len(free) > 0 && free[len(free)-1].off+free[len(free)-1].len == c*qcow2Cluster:
			free[len(free)-1].len += qcow2Cluster
		default:
			free = append(free, byteRange{c * qcow2Cluster, qcow2Cluster})
		}
	}
	return free, nil
}
