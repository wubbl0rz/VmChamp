package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func diskFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "root.qcow2")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func isBusy(err error) bool {
	var b *diskBusyError
	return errors.As(err, &b)
}

// One lock per disk: a second taker gets a *diskBusyError, also in the same
// process; closing releases it. A missing disk is free.
func TestLockDisk(t *testing.T) {
	p := diskFile(t)
	f, err := lockDisk(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDisk(p); !isBusy(err) {
		t.Fatalf("second lock: %v", err)
	}
	if err := diskFree(p); !isBusy(err) || err.Error() != "already running in another vm process: its disk root.qcow2 is locked" {
		t.Errorf("diskFree: %v", err)
	}
	f.Close()
	if err := diskFree(p); err != nil {
		t.Errorf("after close: %v", err)
	}
	if err := diskFree(filepath.Join(t.TempDir(), "gone")); err != nil {
		t.Errorf("missing disk: %v", err)
	}
}

// lockDisks takes all or none.
func TestLockDisksAllOrNone(t *testing.T) {
	a, b := diskFile(t), diskFile(t)
	held, err := lockDisk(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDisks([]string{a, b}); !isBusy(err) {
		t.Fatalf("lockDisks: %v", err)
	}
	if err := diskFree(a); err != nil {
		t.Errorf("a kept locked after the failure: %v", err)
	}
	held.Close()
}

// The vm process holds the lock it got as a file (krunHV.start), after
// vmchamp closed its own; when it dies, even killed, the lock goes with it.
func TestLockDiskHeldByChild(t *testing.T) {
	p := diskFile(t)
	f, err := lockDisk(p)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	cmd.ExtraFiles = []*os.File{f}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := diskFree(p); !isBusy(err) {
		cmd.Process.Kill()
		t.Fatalf("with the child running: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if err := diskFree(p); err != nil {
		t.Errorf("after the child died: %v", err)
	}
}

type fakeTrimmer struct {
	qemu
	trimmed *int
}

func (f fakeTrimmer) trimDisk(string) error { *f.trimmed++; return nil }

// trimDisk and a resize leave a disk alone that a vm process holds.
func TestDiskWritersWaitForLock(t *testing.T) {
	trimmed := 0
	swapHyper(t, fakeTrimmer{trimmed: &trimmed})
	p := diskFile(t)
	f, err := lockDisk(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := trimDisk(p); !isBusy(err) || trimmed != 0 {
		t.Errorf("trim of a held disk: %v, trimmed %d", err, trimmed)
	}
	if err := setDiskSize(VMDisk{Path: p, Format: FormatQcow2}, 1<<30, false); !isBusy(err) {
		t.Errorf("resize of a held disk: %v", err)
	}
	f.Close()
	if err := trimDisk(p); err != nil || trimmed != 1 {
		t.Errorf("trim: %v, trimmed %d", err, trimmed)
	}
}
