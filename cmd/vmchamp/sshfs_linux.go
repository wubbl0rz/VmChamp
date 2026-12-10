package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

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
// would never end. What it said is the error's text.
func runSSHFS(argv []string) error {
	log, err := os.CreateTemp("", "vmchamp-sshfs-*.log")
	if err != nil {
		return err
	}
	defer os.Remove(log.Name())
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		b, _ := os.ReadFile(log.Name())
		if msg := strings.TrimSpace(string(b)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}
