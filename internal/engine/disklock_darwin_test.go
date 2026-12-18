package engine

import (
	"context"
	"testing"
)

// A second vm process on a disk that one holds: krunHV.start refuses it
// before it unpacks or starts anything (libkrun would open it all the same).
func TestKrunStartDiskHeld(t *testing.T) {
	p := diskFile(t)
	f, err := lockDisk(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = krunHV{}.start(context.Background(), VMSpec{Name: "web", RuntimeDir: t.TempDir(),
		Disks: []VMDisk{{Path: p, Format: FormatQcow2}}})
	if !isBusy(err) {
		t.Errorf("start on a held disk: %v", err)
	}
}
