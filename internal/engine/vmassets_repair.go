package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// VMAssetsRepair is what RepairVMAssets did.
type VMAssetsRepair struct {
	Embedded bool   // this build has the bundle; else nothing was done
	Dir      string // its version in the cache
	Was      string // "" fine, "missing", or what was wrong with the copy
	Replaced bool   // extracted anew in its place
	InUse    bool   // running vm machines run from it: checked, not replaced
}

// RepairVMAssets extracts this build's vm tools bundle afresh, checks its
// SHA256SUMS, compares the cached copy and replaces it, unless a run or a
// vm machine uses that version: then it only reports. Holds base/.lock.
func RepairVMAssets(ctx context.Context) (VMAssetsRepair, error) {
	r := VMAssetsRepair{Embedded: vmAssets != nil}
	if vmAssets == nil {
		return r, nil
	}
	base, err := vmAssetsBase()
	if err != nil {
		return r, err
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return r, fmt.Errorf("vm assets: %w", err)
	}
	lctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	unlock, err := LockFile(lctx, filepath.Join(base, vmAssetsLock), nil)
	if err != nil {
		return r, fmt.Errorf("vm assets: %w", err)
	}
	defer unlock()
	r.Dir = bundleDir(base, vmAssets)
	id := filepath.Base(r.Dir)

	fresh, err := os.MkdirTemp(base, ".tmp-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(fresh) // renamed away if it is used
	if err := untarXZ(fresh, vmAssets); err != nil {
		return r, fmt.Errorf("vm assets: the bundle of this vmchamp: %w", err)
	}
	if err := checkSums(fresh); err != nil {
		return r, fmt.Errorf("vm assets: the bundle of this vmchamp does not match its sums: %w", err)
	}
	if err := os.Chmod(fresh, 0o755); err != nil {
		return r, err
	}
	r.Was = compareAssets(r.Dir, fresh)

	release, ok := tryLockVersion(base, id)
	if !ok {
		r.InUse = true
		return r, nil
	}
	defer release()
	if used, err := vmAssetsUsed(base); err != nil {
		return r, err
	} else if used[id] {
		r.InUse = true
		return r, nil
	}
	if isDir(r.Dir) {
		// Renamed away first so a crash leaves only a temp dir, removed next run.
		old, err := os.MkdirTemp(base, ".tmp-")
		if err != nil {
			return r, err
		}
		if err := unix.Rename(r.Dir, old); err != nil {
			os.Remove(old)
			return r, fmt.Errorf("vm assets: %w", err)
		}
		defer os.RemoveAll(old)
	}
	if err := os.Rename(fresh, r.Dir); err != nil {
		return r, fmt.Errorf("vm assets: %w", err)
	}
	r.Replaced = true
	return r, nil
}

// compareAssets says what is wrong with cached dir against fresh, "" if nothing.
func compareAssets(dir, fresh string) string {
	if !isDir(dir) {
		return "missing"
	}
	want, err := os.ReadFile(filepath.Join(fresh, "SHA256SUMS"))
	if err != nil {
		return err.Error()
	}
	got, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return "SHA256SUMS: " + err.Error()
	}
	if !bytes.Equal(got, want) {
		return "SHA256SUMS differs from the bundle's"
	}
	if err := checkSums(dir); err != nil {
		return err.Error()
	}
	return ""
}
