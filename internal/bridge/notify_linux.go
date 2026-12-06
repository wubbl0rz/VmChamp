package bridge

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// Notify tells the user on the host's desktop: notify-send's summary
// and body, if the host has notify-send (libnotify); else, or if it
// fails, nothing. It does not wait for it. The texts must be the host's
// own: a notification server may read markup in the body.
func Notify(summary, body string) {
	prog, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), notifyWait)
		defer cancel()
		cmd := exec.CommandContext(ctx, prog, "--app-name=vmchamp", "--", summary, body)
		// Stdin, Stdout and Stderr stay nil: /dev/null.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.WaitDelay = time.Second
		cmd.Run()
	}()
}

// notifyWait bounds a notify-send (a desktop without a notification
// server may not answer).
const notifyWait = 5 * time.Second
