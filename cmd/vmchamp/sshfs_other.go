//go:build !linux && !darwin

package main

import (
	"errors"
	"io"
)

var errSSHFSLinux = errors.New("vmchamp mounts open works on Linux and macOS only")

const (
	sshfsType     = "fuse.sshfs"
	hostMountKind = "sshfs"
	manualUnmount = "umount"
)

func sshfsSupported() error { return errSSHFSLinux }

func readMountInfo() (string, error) { return "", errSSHFSLinux }

func runSSHFS([]string) error { return errSSHFSLinux }

func prepHostMount(string, string, string, string) (func() error, bool, error) {
	return nil, false, errSSHFSLinux
}

func afterHostMount(io.Writer, string) {}

func unmountSSHFS(string) (bool, error) { return false, errSSHFSLinux }
