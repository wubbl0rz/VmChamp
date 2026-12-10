package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
)

// sudoWrite writes content to path ("" removes it) and has udev apply
// the rules to the plugged-in devices, each step with sudo in the
// foreground (it asks for the password itself, once).
func sudoWrite(ctx context.Context, path, content string) error {
	run := func(in io.Reader, args ...string) error {
		c := exec.CommandContext(ctx, "sudo", append([]string{"-p", "[sudo] password for %u (vmchamp: " + path + "): ", "--"}, args...)...)
		c.Stdin, c.Stdout, c.Stderr = in, io.Discard, os.Stderr
		return c.Run()
	}
	var err error
	if content == "" {
		err = run(os.Stdin, "rm", "-f", "--", path)
	} else {
		err = run(strings.NewReader(content), "tee", "--", path)
	}
	if err != nil {
		return err
	}
	for _, s := range [][]string{
		{"udevadm", "control", "--reload"},
		{"udevadm", "trigger", "--action=add", "--subsystem-match=usb"},
		{"udevadm", "settle", "--timeout=10"},
	} {
		if err := run(os.Stdin, s...); err != nil {
			return err
		}
	}
	return nil
}
