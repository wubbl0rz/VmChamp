package guest

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ClockSlack is how far a vm machine's clock may be off the host's
// before SetTime sets it: less is the latency of the ssh that carries the
// host's time, and not worth a step.
const ClockSlack = 2 * time.Second

// minHostTime is the earliest host time SetTime takes: before it, the
// number is garbage, not a clock.
var minHostTime = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

// now and setClock are the machine's clock, age how long this process
// runs; vars for tests.
var (
	now      = time.Now
	setClock = setRealtime
	age      = procAge
)

// SetTime is `vmchamp internal guest settime <unix-nanos>`, which the bridge runs
// as root when the host's clock may have jumped (it slept) or the
// machine stood still: hostNanos is the host's clock as it sent it. A
// machine clock off by more than ClockSlack, either way, is set to the
// host's, plus the time this process took to start and since the
// comparison (the ssh and sudo before it are not counted: a little
// behind). out gets one line, FormatSetTime's, which ParseSetTime reads
// on the host.
func SetTime(out io.Writer, hostNanos string) error {
	n, err := strconv.ParseInt(hostNanos, 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("settime: %q is not a time in nanoseconds since 1970", hostNanos)
	}
	host := time.Unix(0, n)
	if host.Before(minHostTime) {
		return fmt.Errorf("settime: %s is before %s: not the host's clock", host.UTC().Format(time.RFC3339), minHostTime.Format("2006"))
	}
	// The host's clock went on while this process started (the guest
	// binary is big, and read over virtiofs: up to a second when cold).
	host = host.Add(min(max(age(), 0), ClockSlack))
	t := now()
	off := t.Sub(host) // the machine's clock minus the host's
	if off.Abs() <= ClockSlack {
		_, err := io.WriteString(out, FormatSetTime(off, false))
		return err
	}
	// The time that passed since t counts: only off is wrong.
	if err := setClock(now().Add(-off)); err != nil {
		return fmt.Errorf("settime: setting the clock (off by %s): %w", off, err)
	}
	_, err = io.WriteString(out, FormatSetTime(off, true))
	return err
}

// FormatSetTime is SetTime's line: "set <ns>" or "kept <ns>", ns the
// machine's clock minus the host's before.
func FormatSetTime(off time.Duration, set bool) string {
	word := "kept"
	if set {
		word = "set"
	}
	return word + " " + strconv.FormatInt(int64(off), 10) + "\n"
}

// ParseSetTime reads SetTime's output: how far the machine's clock was
// off the host's (machine minus host), and whether SetTime set it. Its
// last line counts: noise before it (a login's) does not.
func ParseSetTime(s string) (off time.Duration, set bool, err error) {
	s = strings.TrimSpace(s)
	word, num, ok := strings.Cut(s[strings.LastIndexByte(s, '\n')+1:], " ")
	n, nerr := strconv.ParseInt(num, 10, 64)
	if !ok || nerr != nil || (word != "set" && word != "kept") {
		return 0, false, errors.New("settime said " + strconv.Quote(cut(s, 80)))
	}
	return time.Duration(n), word == "set", nil
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
