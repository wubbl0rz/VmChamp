package bridge

import "golang.org/x/sys/unix"

// hostClocks' clocks: one that counts the time the host slept, one that
// does not.
const (
	clockBoot  = unix.CLOCK_BOOTTIME
	clockAwake = unix.CLOCK_MONOTONIC
)
