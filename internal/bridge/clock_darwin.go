package bridge

import "golang.org/x/sys/unix"

// hostClocks' clocks: on macOS CLOCK_MONOTONIC counts the time the host
// slept, CLOCK_UPTIME_RAW does not.
const (
	clockBoot  = unix.CLOCK_MONOTONIC
	clockAwake = unix.CLOCK_UPTIME_RAW
)
