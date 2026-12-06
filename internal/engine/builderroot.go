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

// The builder's root (security audit VM-F6): the image's root.raw is
// fixed once the bootstrap made it: read-only (0444), its sum recorded
// in root.sum, checked before each boot. Each boot of the builder runs
// on a throwaway qcow2 overlay on it, a file of its own with a random
// name in the builder's dir, removed when the builder stops (and any
// left over before the next boot): what a build writes into the
// builder's root (a package's scripts, an escape from its container)
// is gone for the next boot, for every project. Builds that run at the
// same time share one boot (one builder VM, a container each). The data
// disk (dockerd's images, the layer cache) stays.

// builderSumFile is the image dir's sum of root.raw (builderRootSum).
const builderSumFile = "root.sum"

// builderOverlayPrefix and builderOverlayExt name a boot's overlay in
// the builder's dir: root-<random>.qcow2.
const (
	builderOverlayPrefix = "root-"
	builderOverlayExt    = ".qcow2"
)

// rootSumBlock is builderRootSum's block.
const rootSumBlock = 64 << 10

// builderRootSum is sha256 over the size of the file at path and each
// rootSumBlock block that is not all zeros, with its offset: holes are
// skipped (SEEK_DATA, SEEK_HOLE) and count as zeros, so a sparse copy
// (cp --sparse=always) of the same disk has the same sum.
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

// sealBuilderRoot records the sum of the image dir's root.raw and makes
// it read-only: the last step of a bootstrap.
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

// checkBuilderRoot tells whether img's root is the disk its bootstrap
// made: read-only, of the recorded sum.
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

// newBuilderOverlay makes a boot's throwaway overlay on img's root in
// dir, by a random name: no two boots share one, also when one's qemu
// is not gone yet.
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

// dropBuilderOverlays removes the overlays in dir (and their .tmp):
// call it only while no builder runs on them.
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
