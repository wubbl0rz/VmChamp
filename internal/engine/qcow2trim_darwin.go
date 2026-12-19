package engine

import (
	"errors"
	"fmt"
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
