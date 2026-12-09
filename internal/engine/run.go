package engine

import (
	"context"
	"fmt"
	"time"
)

// WaitSSH's pause between tries and minimum try time; vars for tests.
var waitSSHPoll, waitSSHTry = 300 * time.Millisecond, 500 * time.Millisecond

// WaitSSH waits for m's sshd "SSH-" banner (SSHUp): during boot a port may
// accept without sshd, and an exec'd sshd fails before /run/sshd and host keys exist.
func WaitSSH(ctx context.Context, m *Machine, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := SSHUp(ctx, m, min(3*time.Second, max(time.Until(deadline), waitSSHTry)))
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the sshd of %s does not answer after %s: %v", m.Name, timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitSSHPoll):
		}
	}
}
