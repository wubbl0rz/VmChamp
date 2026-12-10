//go:build !linux

package main

import "errors"

var errSSHFSLinux = errors.New("vmchamp mounts open works on Linux only for now")

func sshfsSupported() error { return errSSHFSLinux }

func readMountInfo() (string, error) { return "", errSSHFSLinux }

func runSSHFS([]string) error { return errSSHFSLinux }
