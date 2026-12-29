package fork

import (
	"bytes"
	"io"
	"os"
)

// holeBlock is the unit in which copyHoles looks for zeros: a whole block of
// them, at a multiple of it, becomes a hole.
const holeBlock = 64 << 10

var zeroBlock [holeBlock]byte

// copyHoles writes the next n bytes of r to the empty file f and leaves
// blocks of zeros out: they read as zeros and take no room. So a disk image
// in a home, mostly holes that the tar stream carries as zeros, does not
// take its full size on the target. It returns the bytes f stands for.
func copyHoles(f *os.File, r io.Reader, n int64) (int64, error) {
	if n < holeBlock {
		return io.CopyN(f, r, n)
	}
	buf := make([]byte, holeBlock)
	var off int64
	hole := false // f ends before off
	for off < n {
		b := buf[:min(holeBlock, n-off)]
		if _, err := io.ReadFull(r, b); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return off, err
		}
		if hole = bytes.Equal(b, zeroBlock[:len(b)]); !hole {
			if _, err := f.WriteAt(b, off); err != nil {
				return off, err
			}
		}
		off += int64(len(b))
	}
	if hole {
		return off, f.Truncate(off)
	}
	return off, nil
}
