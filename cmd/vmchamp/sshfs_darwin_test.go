package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On a Mac open starts vmchamp internal nfs-serve (through the sshfs
// seam: nothing runs here), records the mount, and close unmounts it with
// umount; a busy one stays, with the command that forces it.
func TestNFSOpenClose(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	f := fakeSSHFS(t)
	dir := filepath.Join(root, "with space")
	var out strings.Builder
	if err := openSSHFS(&out, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "/var/log", host: dir}); err != nil {
		t.Fatal(err)
	}
	if len(f.mounted) != 1 {
		t.Fatalf("mounted %q", f.mounted)
	}
	a := f.mounted[0]
	if a[1] != "internal" || a[2] != "nfs-serve" || a[4] != conf || a[6] != "open.proj.vmchamp" || a[7] != "/var/log" || a[8] != dir {
		t.Errorf("argv %q", a)
	}
	if got := sshfsOf(p); len(got) != 1 || got[0].Host != dir || !got[0].Made {
		t.Fatalf("record %+v", got)
	}
	f.busy = true
	path, _ := sshfsFileOf(p)
	if _, errs, _ := closeSSHFSAt(path, dir); len(errs) != 1 || !strings.Contains(errs[0].Error(), "umount -f") {
		t.Fatalf("busy close: %v", errs)
	}
	if len(sshfsOf(p)) != 1 {
		t.Fatal("a busy mount left the record")
	}
	f.busy = false
	if lines, errs, _ := closeSSHFSAt(path, dir); len(errs) != 0 || len(lines) != 1 {
		t.Fatalf("close: %q %v", lines, errs)
	}
	last := f.unmount[len(f.unmount)-1]
	if last[0] != "/sbin/umount" || last[len(last)-1] != dir {
		t.Errorf("unmount %q", last)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("close left the dir it made: %v", err)
	}
}

// The mount table from getfsstat reads back through mountType.
func TestEscapeMountInfo(t *testing.T) {
	dir := "/Users/me/mnt/a b\\c"
	line := "0 0 0:0 / " + escapeMountInfo(dir) + " rw - nfs 127.0.0.1:/x rw\n"
	if typ, ok := mountType(line, dir); !ok || typ != "nfs" {
		t.Errorf("mountType = %q, %v", typ, ok)
	}
	if _, err := readMountInfo(); err != nil {
		t.Errorf("readMountInfo: %v", err)
	}
}
