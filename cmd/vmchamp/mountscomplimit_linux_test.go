package main

import (
	"context"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// The completion reads at most its limit of what a machine prints: a
// command that never stops printing is killed, soon and without its
// output in memory; a small listing comes whole.
func TestLimitedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	out, err := limitedOutput(exec.CommandContext(ctx, "sh", "-c", "while :; do echo 0123456789abcdef; done"), 64<<10)
	if err == nil || out != nil || time.Since(start) > 3*time.Second {
		t.Errorf("endless output: %d bytes, %v, ran %v", len(out), err, time.Since(start))
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out, err = limitedOutput(exec.CommandContext(ctx, "head", "-c", "8000000", "/dev/zero"), 64<<10)
	runtime.ReadMemStats(&after)
	if grew := after.TotalAlloc - before.TotalAlloc; err == nil || out != nil || grew > 4<<20 {
		t.Errorf("8 MB of output: %d bytes, %v, %d bytes allocated for a limit of 64 KiB", len(out), err, grew)
	}
	if out, err := limitedOutput(exec.CommandContext(ctx, "sh", "-c", "printf 'a\\nb\\n'"), 64<<10); err != nil || string(out) != "a\nb\n" {
		t.Errorf("a listing: %q, %v", out, err)
	}
	// Exactly the limit is still a listing.
	if out, err := limitedOutput(exec.CommandContext(ctx, "sh", "-c", "printf 1234"), 4); err != nil || string(out) != "1234" {
		t.Errorf("at the limit: %q, %v", out, err)
	}
	if _, err := limitedOutput(exec.CommandContext(ctx, "sh", "-c", "printf 12345"), 4); err == nil {
		t.Error("one byte over the limit: no error")
	}
}
