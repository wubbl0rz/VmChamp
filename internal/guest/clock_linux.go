package guest

import (
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// setRealtime sets the machine's clock (CLOCK_REALTIME).
func setRealtime(t time.Time) error {
	ts := unix.NsecToTimespec(t.UnixNano())
	return unix.ClockSettime(unix.CLOCK_REALTIME, &ts)
}

// procAge is how long this process runs: CLOCK_BOOTTIME now minus its
// start in /proc/self/stat (field 22, in USER_HZ ticks since boot); 0
// if that cannot be read.
func procAge() time.Duration {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0
	}
	// The name (field 2) is in parentheses and may hold spaces.
	_, rest, ok := strings.Cut(string(b), ") ")
	f := strings.Fields(rest)
	if !ok || len(f) < 20 {
		return 0
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64)
	var boot unix.Timespec
	if err != nil || unix.ClockGettime(unix.CLOCK_BOOTTIME, &boot) != nil {
		return 0
	}
	return time.Duration(boot.Nano()) - time.Duration(ticks)*(time.Second/userHZ)
}

// userHZ is the kernel's USER_HZ, which /proc/<pid>/stat counts in.
const userHZ = 100
