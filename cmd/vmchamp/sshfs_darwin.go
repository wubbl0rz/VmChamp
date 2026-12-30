package main

// mounts open on a Mac: no sshfs (macFUSE needs a kext or a toggle), but
// the Mac's own NFS client. vmchamp internal nfs-serve serves the dir of
// the machine (over SFTP through the ssh entry, as sshfs does) as NFSv3
// on 127.0.0.1 and mounts it with mount_nfs as the user: no sudo, nothing
// to install. See package nfsserve for why the export is safe from other
// local users.

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshfsType is the file system type of an open mount (mountType); on a
// Mac it is NFS.
const sshfsType = "nfs"

// hostMountKind names what mounts open mounts with; manualUnmount is the
// command that unmounts one by hand.
const (
	hostMountKind = "nfs"
	manualUnmount = "umount"
)

// nfsMountOptions: soft, so a dead server gives errors, not hangs;
// actimeo=1 for files the machine changes; nfc for names stored as NFD;
// locallocks (NFSv3 locks would need lockd); nobrowse keeps it out of the
// Finder sidebar; nosuid, nodev, noexec as sshfs gets them on Linux.
const nfsMountOptions = "locallocks,nfc,actimeo=1,soft,intr,timeo=10,retrans=3,rdirplus," +
	"rsize=1048576,wsize=1048576,readahead=16,nobrowse,nosuid,nodev,noexec"

func sshfsSupported() error { return nil }

// runSSHFS runs argv (nfsServeArgv): vmchamp internal nfs-serve, until
// it says the mount is there.
func runSSHFS(argv []string) error { return startNFSServe(argv) }

// nfsServeArgv is the command line of the server that mounts the
// machine's dir remote at dir, over the ssh entry conf's alias.
func nfsServeArgv(exe, conf, alias, remote, dir string) []string {
	return []string{exe, "internal", "nfs-serve", "--conf", conf, "--alias", alias, remote, dir}
}

// cstr is a C string in b.
func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

// escapeMountInfo escapes s as mountinfo does (\040 a space).
func escapeMountInfo(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\n', '\\':
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// mountTable is the mounted file systems (getfsstat).
func mountTable() ([]unix.Statfs_t, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	buf := make([]unix.Statfs_t, n+8)
	n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// readMountInfo is the mount table as mountinfo lines, for mountType.
func readMountInfo() (string, error) {
	t, err := mountTable()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range t {
		fmt.Fprintf(&b, "0 0 0:0 / %s rw - %s %s rw\n", escapeMountInfo(cstr(s.Mntonname[:])),
			cstr(s.Fstypename[:]), escapeMountInfo(cstr(s.Mntfromname[:])))
	}
	return b.String(), nil
}

// nfsFrom is what is mounted at dir if it is an NFS mount (server:path).
func nfsFrom(dir string) (string, bool) {
	t, err := mountTable()
	if err != nil {
		return "", false
	}
	from, ok := "", false
	for _, s := range t {
		if cstr(s.Mntonname[:]) == dir && cstr(s.Fstypename[:]) == "nfs" {
			from, ok = cstr(s.Mntfromname[:]), true
		}
	}
	return from, ok
}

// prepHostMount: what starts vmchamp internal nfs-serve for the machine's
// dir remote at dir; it contains symlinks (nfsserve.Contain).
func prepHostMount(conf, alias, remote, dir string) (func() error, bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, false, err
	}
	return func() error { return sshfsMount(nfsServeArgv(exe, conf, alias, remote, dir)) }, true, nil
}

// startNFSServe starts the server detached and waits until it says the
// mount is there ("ready") or what failed.
func startNFSServe(argv []string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = w, w
	cmd.SysProcAttr = detachedProc()
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		w.Close()
		return err
	}
	w.Close()
	go cmd.Wait()
	said := make(chan []string, 1)
	go func() {
		var lines []string
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			if sc.Text() == "ready" {
				said <- nil
				return
			}
			lines = append(lines, sc.Text())
		}
		said <- append(lines, "")
	}()
	select {
	case lines := <-said:
		if lines == nil {
			return nil
		}
		return errors.New(cmp.Or(strings.TrimSpace(strings.Join(lines, "\n")), "the NFS server ended"))
	case <-time.After(60 * time.Second):
		cmd.Process.Kill()
		return errors.New("the NFS server did not mount it within a minute")
	}
}

// afterHostMount reads dir once: macOS asks each app before it reads a
// network volume (a dialog in the GUI; over ssh it just refuses).
func afterHostMount(w io.Writer, dir string) {
	if _, err := os.ReadDir(dir); errors.Is(err, fs.ErrPermission) {
		ui.Warn(w, "macOS keeps this terminal from reading network volumes: allow it in System Settings → Privacy & Security → Files and Folders "+
			"(over ssh: Sharing → Remote Login → Allow full disk access for remote users)")
	}
}

// unmountSSHFS unmounts dir with umount; a busy one stays (macOS has no
// lazy unmount, and a forced one breaks the files open there).
func unmountSSHFS(dir string) (lazy bool, err error) {
	out, err := sshfsUnmount("/sbin/umount", dir)
	if err == nil {
		return false, nil
	}
	if strings.Contains(strings.ToLower(out), "busy") {
		return false, fmt.Errorf("%s is busy: a program has files open there · close them, or force it: %s",
			tildePath(dir), ui.Cyan("umount -f "+shellWord(tildePath(dir))))
	}
	return false, fmt.Errorf("umount %s: %s", dir, cmp.Or(strings.TrimSpace(out), err.Error()))
}
