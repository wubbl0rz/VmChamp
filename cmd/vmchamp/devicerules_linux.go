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
		c := exec.CommandContext(ctx, "sudo", append([]string{"-p", "[sudo] password for %u (vmchamp): ", "--"}, args...)...)
		c.Stdin, c.Stdout, c.Stderr = in, io.Discard, os.Stderr
		return c.Run()
	}
	for i, s := range sudoWriteSteps(path, content) {
		in := io.Reader(os.Stdin)
		if i == 0 && content != "" {
			in = strings.NewReader(content)
		}
		if err := run(in, s...); err != nil {
			return err
		}
	}
	return nil
}
