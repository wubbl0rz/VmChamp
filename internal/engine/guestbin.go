package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// A vm machine gets this vmchamp's static binary for its guest tools, so they
// update without a new base. It is shared read-only by virtiofsd --readonly
// (plan.GuestBinTag) from a dir holding only a copy of it, keyed by SHA-256:
// the guest can't write it and sees no other host files. A copy, not a hard
// link: a binary overwritten in place would change under a running machine.
// Boots prune dirs no runtime dir names (guestBinRef), under the lock.

// guestBinRef is the runtime-dir file naming the guest binary dir in use.
const guestBinRef = "guestbin"

func guestBinRoot() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "guestbin"), nil
}

// guestBinExe is the binary a guest of the GOARCH arch gets, checked
// static; a var for tests.
var guestBinExe = func(arch string) (string, error) { return GuestBinary(MachineArch(arch)) }

// ensureGuestBin fills the guest binary dir of this vmchamp for a vm of
// the GOARCH arch ("" the host's), records it in run and prunes unused dirs.
func ensureGuestBin(ctx context.Context, run, arch string) (string, error) {
	exe, err := guestBinExe(arch)
	if err != nil {
		return "", fmt.Errorf("a vm machine gets the binary of this vmchamp: %w", err)
	}
	root, err := guestBinRoot()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	unlock, err := LockFile(ctx, filepath.Join(root, "lock"), nil)
	if err != nil {
		return "", err
	}
	defer unlock()
	dir, err := fillGuestBin(root, exe)
	if err != nil {
		return "", fmt.Errorf("the guest binary: %w", err)
	}
	if err := os.WriteFile(filepath.Join(run, guestBinRef), []byte(dir+"\n"), 0o600); err != nil {
		return "", err
	}
	pruneGuestBins(root, guestBinsInUse())
	return dir, nil
}

// guestBinID names the guest binary b: the start of its SHA-256.
func guestBinID(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// GuestBinID names this vmchamp's guest binary for a vm of the GOARCH
// arch ("" the host's), as its dir is named: a running vm whose
// MachinePaths.GuestBin has another name booted with the guest binary of
// another vmchamp, and keeps it until its next start.
func GuestBinID(arch string) (string, error) {
	exe, err := guestBinExe(arch)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	return guestBinID(b), nil
}

// fillGuestBin copies exe (0555) into root/<sha256[:16]> unless there. The
// dir stays writable so rm -rf of the cache can remove it.
func fillGuestBin(root, exe string) (string, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, guestBinID(b))
	bin := filepath.Join(dir, plan.GuestBinName)
	if fi, err := os.Stat(bin); err == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(b)) {
		return dir, nil
	}
	tmp, err := os.MkdirTemp(root, "new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// The guest sees host modes and owner: let every guest user run it.
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, plan.GuestBinName), b, 0o555); err != nil {
		return "", err
	}
	removeGuestBin(dir) // incomplete: no binary of the right size
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// guestBinsInUse are the guest binary dirs named by runtime dirs.
func guestBinsInUse() map[string]bool {
	in := map[string]bool{}
	base, _ := vmRuntimePath("")
	entries, err := os.ReadDir(base)
	if err != nil {
		return in
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(base, e.Name(), guestBinRef))
		if err == nil {
			in[strings.TrimSpace(string(b))] = true
		}
	}
	return in
}

// pruneGuestBins removes unused dirs in root, leftover new-* too.
func pruneGuestBins(root string, inUse map[string]bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		if e.IsDir() && !inUse[dir] {
			removeGuestBin(dir)
		}
	}
}

// removeGuestBin removes a guest binary dir.
func removeGuestBin(dir string) { os.RemoveAll(dir) }
