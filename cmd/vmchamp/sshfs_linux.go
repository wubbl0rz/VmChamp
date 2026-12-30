package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshfsType is the file system type of an sshfs mount in mountinfo.
const sshfsType = "fuse.sshfs"

// hostMountKind names what mounts open mounts with; manualUnmount is the
// command that unmounts one by hand.
const (
	hostMountKind = "sshfs"
	manualUnmount = "fusermount3 -u"
)

// prepHostMount finds the host's sshfs: what mounts the machine's dir
// remote (absolute) at dir over the ssh entry conf's alias, and whether
// it contains symlinks (sshfsArgv).
func prepHostMount(conf, alias, remote, dir string) (func() error, bool, error) {
	bin, err := sshfsLookPath("sshfs")
	if err != nil {
		return nil, false, fmt.Errorf("sshfs is not installed on this host · install it: %s", ui.Cyan(sshfsInstallHint(sshfsOSRelease())))
	}
	contain := sshfsContain(bin)
	return func() error { return sshfsMount(sshfsArgv(bin, conf, alias, remote, dir, contain)) }, contain, nil
}

// afterHostMount: nothing to check after an sshfs mount.
func afterHostMount(io.Writer, string) {}

// sshfsSupported: sshfs mounts are made on Linux.
func sshfsSupported() error { return nil }

// readMountInfo is this process's mount table.
func readMountInfo() (string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	return string(b), err
}

// runSSHFS runs sshfs (argv) until the mount is there; sshfs then goes
// on in the background. Its output goes to a file, not a pipe: the ssh
// it starts keeps the stream open as long as the mount lives, so a pipe
// would never end. What it said is the error's text (sshfsSaid).
func runSSHFS(argv []string) error {
	log, err := os.CreateTemp("", "vmchamp-sshfs-*.log")
	if err != nil {
		return err
	}
	defer os.Remove(log.Name())
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = log, log
	hostproc.InheritNothing()
	if err := cmd.Run(); err != nil {
		b, _ := os.ReadFile(log.Name())
		if msg := sshfsSaid(string(b)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// unmountSSHFS unmounts dir with fusermount3 (else fusermount); a busy
// one lazily (-z): it goes once nothing uses it any more.
func unmountSSHFS(dir string) (lazy bool, err error) {
	bin := ""
	for _, b := range []string{"fusermount3", "fusermount"} {
		if p, err := sshfsLookPath(b); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return false, errors.New("neither fusermount3 nor fusermount is installed (package fuse3)")
	}
	out, err := sshfsUnmount(bin, "-u", dir)
	if err == nil {
		return false, nil
	}
	if !strings.Contains(strings.ToLower(out), "busy") {
		return false, fmt.Errorf("%s -u %s: %s", filepath.Base(bin), dir, cmp.Or(strings.TrimSpace(out), err.Error()))
	}
	if out, err := sshfsUnmount(bin, "-u", "-z", dir); err != nil {
		return false, fmt.Errorf("%s -u -z %s: %s", filepath.Base(bin), dir, cmp.Or(strings.TrimSpace(out), err.Error()))
	}
	return true, nil
}
