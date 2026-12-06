package engine

import (
	"context"
	"fmt"
	"time"
)

// WaitSSH waits until m's sshd answers with its "SSH-" banner (SSHUp),
// through boot: until then a port may take connections without sshd, and
// an exec'd sshd fails without /run/sshd or its host keys.
func WaitSSH(ctx context.Context, m *Machine, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := SSHUp(ctx, m, min(3*time.Second, max(time.Until(deadline), 500*time.Millisecond)))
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
		case <-time.After(300 * time.Millisecond):
		}
	}
}
