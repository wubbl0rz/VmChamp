//go:build krun && darwin && arm64

package main

/*
#include <fcntl.h>
#include <stdint.h>
#include <sys/param.h>

// In libsystem_sandbox since OS X 10.6, but in no header; Chromium and
// Firefox call it too. sandbox_init, which is in <sandbox.h>, takes no params.
int sandbox_init_with_parameters(const char *profile, uint64_t flags, const char *const params[], char **err);

static int getpath(int fd, char buf[MAXPATHLEN]) { return fcntl(fd, F_GETPATH, buf); }
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

// confine puts this process into s's sandbox, for good.
func confine(s krun.Spec) error {
	s, err := realPaths(s)
	if err != nil {
		return err
	}
	profile, params := s.Sandbox()
	argv := make([]*C.char, 0, len(params)+1)
	for _, p := range params {
		argv = append(argv, C.CString(p))
	}
	argv = append(argv, nil)
	var msg *C.char
	if C.sandbox_init_with_parameters(C.CString(profile), 0, &argv[0], &msg) != 0 {
		return fmt.Errorf("sandbox: %s", C.GoString(msg))
	}
	return nil
}

// realPaths is s with every path as the kernel calls it.
func realPaths(s krun.Spec) (krun.Spec, error) {
	var errs []error
	file := func(p string) string {
		r, err := filepath.EvalSymlinks(p)
		errs = append(errs, err)
		return r
	}
	// made is a file that may not be there yet.
	made := func(p string) string { return filepath.Join(file(filepath.Dir(p)), filepath.Base(p)) }
	s.Kernel, s.Initrd = file(s.Kernel), file(s.Initrd)
	s.PidFile, s.Control = made(s.PidFile), made(s.Control)
	if s.Display != nil {
		d := *s.Display
		d.Socket = made(d.Socket)
		s.Display = &d
	}
	if s.Net != "" {
		s.Net = file(s.Net)
	}
	disks := make([]krun.Disk, len(s.Disks))
	for i, d := range s.Disks {
		d.Path = file(d.Path)
		backing := make([]string, len(d.Backing))
		for j, p := range d.Backing {
			backing[j] = file(p)
		}
		d.Backing = backing
		disks[i] = d
	}
	s.Disks = disks
	shares := make([]krun.Share, len(s.Shares))
	for i, sh := range s.Shares {
		p, err := dirPath(sh.Dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("share %s: %w", sh.Tag, err))
		}
		sh.Dir = p
		shares[i] = sh
	}
	s.Shares = shares
	vsock := make([]krun.VsockPort, len(s.Vsock))
	for i, v := range s.Vsock {
		v.Socket = made(v.Socket)
		vsock[i] = v
	}
	s.Vsock = vsock
	return s, errors.Join(errs...)
}

// dirPath is the path of the directory dir, which may be given by its number
// (/.vol/<device>/<inode>, krun.Share).
func dirPath(dir string) (string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s: not a directory", dir)
	}
	var buf [C.MAXPATHLEN]C.char
	if r, err := C.getpath(C.int(f.Fd()), &buf[0]); r != 0 {
		return "", &os.PathError{Op: "F_GETPATH", Path: dir, Err: err}
	}
	return C.GoString(&buf[0]), nil
}
