package engine

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// The builder vm of beta.2 and before: vmchamp-builder-vm, its images,
// data disk and logs in <cache>/vm/builder. Nothing starts it any more:
// self status lists it, self repair and self uninstall remove it. The
// next vm build sets up the builder (QBuilderName) anew.
const oldQBuilderName = "vmchamp-builder-vm"

// oldQBuilderPaths are its dir and runtime dir (neither made).
func oldQBuilderPaths() (dir, run string, err error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", "", err
	}
	_, run = vmRuntimePath(builderRunName(oldQBuilderName))
	return filepath.Join(cache, "vm", "builder"), run, nil
}

// OldQBuilder is the builder vm of an earlier vmchamp, if it is there
// (its dir, or it runs): its name, whether it runs, what its dir takes.
type OldQBuilder struct {
	Name    string
	Running bool
	Size    int64
}

// FindOldQBuilder looks for the builder vm of an earlier vmchamp.
func FindOldQBuilder() (OldQBuilder, bool) {
	dir, run, err := oldQBuilderPaths()
	if err != nil {
		return OldQBuilder{}, false
	}
	_, running := vmAlive(run)
	_, serr := os.Stat(dir)
	if serr != nil && !running {
		return OldQBuilder{}, false
	}
	return OldQBuilder{Name: oldQBuilderName, Running: running, Size: treeUsage(dir)}, true
}

// DeleteOldQBuilder stops the builder vm of an earlier vmchamp and
// removes its dir. Call it holding EngineQBuilder's lock exclusively:
// that vmchamp takes the same lock while it builds.
func DeleteOldQBuilder(ctx context.Context) error {
	dir, run, err := oldQBuilderPaths()
	if err != nil {
		return err
	}
	if err := vmStop(ctx, run, 30*time.Second); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}
