package engine

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// The builder's root (audit VM-F6): root.raw is sealed after bootstrap
// (0444, sum in root.sum, checked before each boot) and each boot runs on a
// throwaway, randomly named qcow2 overlay, removed at stop. So whatever a
// build writes into the root (package scripts, a container escape) is gone
// for the next boot and every other project. The data disk stays.

// builderSumFile holds root.raw's builderRootSum.
const builderSumFile = "root.sum"

// A boot's overlay is root-<random>.qcow2.
const (
	builderOverlayPrefix = "root-"
	builderOverlayExt    = ".qcow2"
)

// rootSumBlock is builderRootSum's block.
const rootSumBlock = 64 << 10

// builderRootSum is sha256 over path's size and each non-zero block with its
// offset; holes count as zeros, so a sparse copy has the same sum.
func builderRootSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := fi.Size()
	h := sha256.New()
	var num [8]byte
	binary.BigEndian.PutUint64(num[:], uint64(size))
	h.Write(num[:])
	buf := make([]byte, rootSumBlock)
	zero := make([]byte, rootSumBlock)
	fd := int(f.Fd())
	for off := int64(0); off < size; {
		data, err := unix.Seek(fd, off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break // only a hole is left
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		hole, err := unix.Seek(fd, data, unix.SEEK_HOLE)
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		// Whole blocks: the extent's start rounded down, its end up.
		for b := data / rootSumBlock * rootSumBlock; b < hole; b += rootSumBlock {
			n, err := f.ReadAt(buf, b)
			if err != nil && err != io.EOF {
				return "", fmt.Errorf("%s: %w", path, err)
			}
			if bytes.Equal(buf[:n], zero[:n]) {
				continue
			}
			binary.BigEndian.PutUint64(num[:], uint64(b))
			h.Write(num[:])
			h.Write(buf[:n])
		}
		off = (hole + rootSumBlock - 1) / rootSumBlock * rootSumBlock
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sealBuilderRoot records root.raw's sum and makes it read-only (bootstrap's last step).
func sealBuilderRoot(dir string) error {
	root := filepath.Join(dir, "root.raw")
	sum, err := builderRootSum(root)
	if err != nil {
		return err
	}
	if err := os.Chmod(root, 0o444); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, builderSumFile), []byte(sum+"\n"), 0o444)
}

// checkBuilderRoot checks img's root is read-only and has the recorded sum.
func checkBuilderRoot(img BuilderImage) error {
	want, err := os.ReadFile(filepath.Join(filepath.Dir(img.Root), builderSumFile))
	if err != nil {
		return err
	}
	fi, err := os.Lstat(img.Root)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o222 != 0 {
		return fmt.Errorf("%s: not a read-only file (%s)", img.Root, fi.Mode())
	}
	got, err := builderRootSum(img.Root)
	if err != nil {
		return err
	}
	if got != strings.TrimSpace(string(want)) {
		return fmt.Errorf("%s: its sum is not the one its bootstrap recorded", img.Root)
	}
	return nil
}

// newBuilderOverlay makes a boot's overlay in dir, randomly named so no two
// boots share one, even while an old qemu lingers.
func newBuilderOverlay(dir string, img BuilderImage) (string, error) {
	size, err := diskSize(img.Root, FormatRaw)
	if err != nil {
		return "", err
	}
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	p := filepath.Join(dir, builderOverlayPrefix+hex.EncodeToString(r[:])+builderOverlayExt)
	if err := createQcow2(p, img.Root, FormatRaw, size); err != nil {
		return "", err
	}
	return p, nil
}

// dropBuilderOverlays removes the overlays in dir; only while no builder runs.
func dropBuilderOverlays(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, builderOverlayPrefix) && (strings.HasSuffix(n, builderOverlayExt) || strings.HasSuffix(n, builderOverlayExt+".tmp")) {
			if err := os.Remove(filepath.Join(dir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
