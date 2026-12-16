package engine

import (
	"bytes"
	"compress/gzip"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// The arm64 distros pack their kernels differently, and a hypervisor without
// firmware (libkrun) takes the plain Image only:
//
//   - Debian: the Image;
//   - Ubuntu up to 24.04: the Image, gzipped;
//   - Fedora, EL: EFI zboot, a PE file that unpacks itself (EL gzip, Fedora zstd);
//   - Ubuntu from 26.04: an EFI stub with device trees, a zboot in its
//     section .linux.

// kernelImageMax bounds an unpacked kernel (Debian sid's: 48 MiB).
const kernelImageMax = 256 << 20

// arm64ImageMagic is at arm64ImageMagicAt in an arm64 Image's header.
const (
	arm64ImageMagic   = "ARM\x64"
	arm64ImageMagicAt = 56
)

// zboot's header (drivers/firmware/efi/libstub/zboot-header.S): the payload's
// offset and size, little endian, and its compression's name.
const (
	zbootMagic     = "MZ\x00\x00zimg"
	zbootPayloadAt = 8
	zbootTypeAt    = 24
	zbootHeaderLen = 56
)

// arm64Image returns the plain Image in the arm64 kernel file b, b itself if
// it is one.
func arm64Image(b []byte) ([]byte, error) {
	// At most a stub, its zboot, and that one's payload.
	for range 4 {
		switch {
		case len(b) > arm64ImageMagicAt+4 && string(b[arm64ImageMagicAt:][:4]) == arm64ImageMagic:
			return b, nil
		case bytes.HasPrefix(b, []byte("\x1f\x8b")):
			var err error
			if b, err = unpackKernel("gzip", b); err != nil {
				return nil, err
			}
		case bytes.HasPrefix(b, []byte(zbootMagic)):
			if len(b) < zbootHeaderLen {
				return nil, errors.New("kernel: cut off in its zboot header")
			}
			off, size := uint64(binary.LittleEndian.Uint32(b[zbootPayloadAt:])), uint64(binary.LittleEndian.Uint32(b[zbootPayloadAt+4:]))
			if off+size > uint64(len(b)) {
				return nil, errors.New("kernel: its zboot payload is cut off")
			}
			typ, _, _ := bytes.Cut(b[zbootTypeAt:zbootHeaderLen], []byte{0})
			var err error
			if b, err = unpackKernel(string(typ), b[off:off+size]); err != nil {
				return nil, err
			}
		case bytes.HasPrefix(b, []byte("MZ")):
			f, err := pe.NewFile(bytes.NewReader(b))
			if err != nil {
				return nil, fmt.Errorf("kernel: an EFI program: %w", err)
			}
			s := f.Section(".linux")
			if s == nil {
				return nil, errors.New("kernel: an EFI program without a kernel in it (no section .linux)")
			}
			if b, err = s.Data(); err != nil {
				return nil, fmt.Errorf("kernel: section .linux: %w", err)
			}
			// The section is padded to the file's alignment.
			b = b[:min(len(b), int(s.VirtualSize))]
		default:
			return nil, fmt.Errorf("kernel: no arm64 kernel in a format known here (starts with %x)", b[:min(len(b), 8)])
		}
	}
	return nil, errors.New("kernel: packed too many times")
}

// unpackArm64Kernel replaces the arm64 kernel file path by its plain Image.
// Every boot of every machine on the base reads it, so it is done once.
func unpackArm64Kernel(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	img, err := arm64Image(b)
	if err != nil {
		return err
	}
	if len(img) == len(b) {
		return nil
	}
	return fsutil.WriteFile(path, img, 0o644)
}

// plainKernel checks that the kernel file path is a plain arm64 Image:
// libkrun starts anything.
func plainKernel(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, len(arm64ImageMagic))
	if _, err := f.ReadAt(b, arm64ImageMagicAt); err != nil || string(b) != arm64ImageMagic {
		return fmt.Errorf("kernel %s: not a plain arm64 Image", path)
	}
	return nil
}

// unpackKernel decompresses b of the zboot compression typ, up to kernelImageMax.
func unpackKernel(typ string, b []byte) ([]byte, error) {
	var r io.Reader
	var err error
	switch typ {
	case "gzip":
		r, err = gzip.NewReader(bytes.NewReader(b))
	case "zstd":
		var d *zstd.Decoder
		if d, err = zstd.NewReader(bytes.NewReader(b), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(kernelImageMax)); err == nil {
			defer d.Close()
			r = d
		}
	case "xzkern", "xz":
		r, err = xz.NewReader(bytes.NewReader(b))
	default:
		return nil, fmt.Errorf("kernel: compressed with %q, which vmchamp cannot unpack", typ)
	}
	if err != nil {
		return nil, fmt.Errorf("kernel: %s: %w", typ, err)
	}
	out, err := io.ReadAll(io.LimitReader(r, kernelImageMax+1))
	if err != nil {
		return nil, fmt.Errorf("kernel: %s: %w", typ, err)
	}
	if len(out) > kernelImageMax {
		return nil, fmt.Errorf("kernel: over %d MiB unpacked", kernelImageMax>>20)
	}
	return out, nil
}
