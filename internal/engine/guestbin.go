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

// The guest binary: a vm machine gets this vmchamp's own static binary,
// as a container gets it in its boot volume (containerboot.go), for the
// guest tools that run from it (vmchamp internal reclaimd, vmchamp internal guest …): they
// update with vmchamp, without a new base. It is a read-only virtiofs
// share (plan.GuestBinTag, virtiofsd --readonly) of a dir that holds only
// the binary: a copy, by its SHA-256, in guestBinRoot. The guest mounts
// it read-only at plan.GuestBinDir (vm-mounts); virtiofsd refuses every
// write whatever the guest mounts, and the host's other files are not
// in the share.
//
// A copy, not the binary's own dir (it has others) nor a hard link (a
// binary replaced in place, cp over it, would change under a running
// machine). One dir per binary, never changed once complete; a boot
// prunes those no machine's runtime dir names (guestBinRef) any more,
// under guestBinLock, as a boot records its own there before the lock
// goes.

// guestBinRef is the file in a machine's runtime dir that names the
// guest binary dir it boots with.
const guestBinRef = "guestbin"

// guestBinRoot is <cache>/vmchamp/vm/guestbin.
func guestBinRoot() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "guestbin"), nil
}

// guestBinExe is the binary the guest gets: this static vmchamp
// (initBinary's check); a var for tests.
var guestBinExe = func() (string, error) {
	p, err := helperExe()
	if err != nil {
		return "", err
	}
	if err := staticELF(p); err != nil {
		return "", err
	}
	return p, nil
}

// ensureGuestBin makes sure the guest binary dir of this vmchamp is
// there, complete, records it in the runtime dir run (guestBinRef) and
// prunes the dirs no machine names. It returns the dir.
func ensureGuestBin(ctx context.Context, run string) (string, error) {
	exe, err := guestBinExe()
	if err != nil {
		return "", fmt.Errorf("a vm machine gets this vmchamp's own binary: %w", err)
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

// fillGuestBin copies exe into its dir in root, <sha256[:16]>, unless it
// is there; the binary read-only (0555). The dir is 0755, writable:
// one that is not is one rm -rf of the cache cannot remove.
func fillGuestBin(root, exe string) (string, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	dir := filepath.Join(root, hex.EncodeToString(sum[:])[:16])
	bin := filepath.Join(dir, plan.GuestBinName)
	if fi, err := os.Stat(bin); err == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(b)) {
		return dir, nil
	}
	tmp, err := os.MkdirTemp(root, "new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// The guest sees the host's modes and owner (this user's uid): every
	// user there may run it.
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

// guestBinsInUse are the guest binary dirs the machines' runtime dirs
// name (guestBinRef): those running or about to.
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

// pruneGuestBins removes the dirs in root that are not in use, the
// left-overs of a fill (new-*) too.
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
