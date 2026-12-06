package main

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// clockBackend answers vmchamp internal guest settime as a machine whose clock
// is off by off, and records the command and its user.
type clockBackend struct {
	engine.Backend
	off  time.Duration
	argv []string
	user string
	fail string
	// flood: bytes written to stdout and stderr (as a machine's root
	// may) before failing.
	flood int
}

func (c *clockBackend) Exec(_ context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	c.argv, c.user = o.Command, o.User
	if c.flood > 0 {
		chunk := []byte(strings.Repeat("y", 64<<10))
		for range c.flood / len(chunk) {
			o.Stdout.Write(chunk)
			o.Stderr.Write(chunk)
		}
		return &engine.ExecError{Command: o.Command, Code: 1}
	}
	if c.fail != "" {
		fmt.Fprintln(o.Stderr, c.fail)
		return &engine.ExecError{Command: o.Command, Code: 1}
	}
	fmt.Fprint(o.Stdout, guest.FormatSetTime(c.off, c.off.Abs() > guest.ClockSlack))
	return nil
}

// A vm's clock is set by the guest binary, as root, from the host's
// clock as it was sent; a container has the host's: nothing to set.
func TestGuestClock(t *testing.T) {
	p := isolatedProject(t)
	if guestClock(&engine.Machine{Backend: engine.BackendDocker}, &clockBackend{}, p) != nil {
		t.Error("a container's clock is set")
	}
	if guestClock(nil, &clockBackend{}, p) != nil {
		t.Error("no machine, but a clock to set")
	}
	b := &clockBackend{off: -3 * time.Minute}
	set := guestClock(&engine.Machine{Backend: engine.BackendVM}, b, p)
	before := time.Now()
	off, did, err := set(context.Background())
	if err != nil || off != -3*time.Minute || !did {
		t.Fatalf("%v %v %v", off, did, err)
	}
	if b.user != "" || len(b.argv) != 5 || b.argv[0] != plan.GuestBin || b.argv[1] != "internal" || b.argv[2] != "guest" || b.argv[3] != "settime" {
		t.Fatalf("ran %q as %q", b.argv, b.user)
	}
	n, err := strconv.ParseInt(b.argv[4], 10, 64)
	if sent := time.Unix(0, n); err != nil || sent.Before(before.Add(-time.Second)) || sent.After(time.Now()) {
		t.Errorf("sent %q, not the host's clock now", b.argv[4])
	}
	b.fail = "vmchamp: settime: setting the clock: operation not permitted"
	if _, _, err := set(context.Background()); err == nil || !strings.Contains(err.Error(), "operation not permitted") {
		t.Errorf("failure: %v", err)
	}
}

// floodAlloc is what the host allocates while f takes a machine's
// endless output.
func floodAlloc(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// A machine that answers settime with endless output does not take the
// host's memory: the bridge keeps the head of it.
func TestGuestClockFlood(t *testing.T) {
	p := isolatedProject(t)
	b := &clockBackend{flood: 64 << 20}
	set := guestClock(&engine.Machine{Backend: engine.BackendVM}, b, p)
	var err error
	if got := floodAlloc(func() { _, _, err = set(context.Background()) }); got > 8<<20 {
		t.Errorf("allocated %d MiB for 64 MiB of output", got>>20)
	}
	if err == nil || len(err.Error()) > 400 {
		t.Errorf("err %.100v", err)
	}
}

// probe keeps probeMax of what a probe prints.
func TestProbeFlood(t *testing.T) {
	b := &clockBackend{flood: 64 << 20}
	var out string
	got := floodAlloc(func() { _, out, _ = probe(context.Background(), b, "app", "true", time.Minute) })
	if got > 8<<20 || len(out) > probeMax {
		t.Errorf("allocated %d MiB, kept %d bytes of 64 MiB", got>>20, len(out))
	}
}
