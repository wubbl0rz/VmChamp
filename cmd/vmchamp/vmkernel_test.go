package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestKernelLine(t *testing.T) {
	waits := engine.KernelInfo{Now: "6.1", Next: "6.2"}
	for _, c := range []struct {
		i                engine.KernelInfo
		running, verbose bool
		want             string
	}{
		{waits, true, false, "6.1 · 6.2 after stop and start"},
		{waits, false, false, "6.1 · 6.2 at the next start"},
		{engine.KernelInfo{Now: "6.1", Next: "6.2", Late: true}, true, false, "6.1 · 6.2 after stop and start, once more"},
		{engine.KernelInfo{Now: "6.1"}, true, false, ""},
		{engine.KernelInfo{Now: "6.1"}, true, true, "6.1"},
		{engine.KernelInfo{}, true, true, ""},
	} {
		if got := ui.Plain(kernelLine(c.i, c.running, c.verbose)); got != c.want {
			t.Errorf("%+v: %q, want %q", c.i, got, c.want)
		}
	}
	if kernelItems(waits) != nil {
		t.Error("a warning of a kernel that waits")
	}
	is := kernelItems(engine.KernelInfo{Now: "6.1", Failed: "6.2", Console: "/m/console.kernel.log"})
	if len(is) != 1 || is[0].Status != check.Warn || is[0].Detail != "6.2 did not get to a login, the machine keeps 6.1" || is[0].Hint != "less /m/console.kernel.log · its console" {
		t.Errorf("%+v", is)
	}
}

func TestKernelRefused(t *testing.T) {
	is := kernelItems(engine.KernelInfo{Now: "6.1", Failed: "6.2", Refused: "no x86 kernel (bzImage)"})
	if len(is) != 1 || is[0].Detail != "6.2 is refused, the machine keeps 6.1: no x86 kernel (bzImage)" || is[0].Hint != "" {
		t.Errorf("%+v", is)
	}
}

// kernelBackend is a backend whose machine has the kernels of news, one a look.
type kernelBackend struct {
	engine.VMBackend
	news  []error // nil: a kernel
	taken int
	done  func()
}

func (b *kernelBackend) KernelNews(context.Context, string) (bool, error) {
	if len(b.news) == 0 {
		b.done()
		return false, nil
	}
	err := b.news[0]
	b.news = b.news[1:]
	return err == nil, err
}

func (b *kernelBackend) TakeKernel(context.Context, string) (string, error) {
	b.taken++
	return "6.2", nil
}

func TestWatchKernel(t *testing.T) {
	first, every := kernelFirst, kernelEvery
	t.Cleanup(func() { kernelFirst, kernelEvery = first, every })
	kernelFirst, kernelEvery = time.Millisecond, time.Millisecond
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	down := errors.New("no answer\x1b[2J")
	b := &kernelBackend{news: []error{down, down, nil}, done: cancel}
	var said []string
	watchKernel(ctx, b, &project.Project{Name: "p"}, func(f string, a ...any) { said = append(said, strings.TrimSpace(fmt.Sprintf(f, a...))) })
	want := []string{"its newer kernel: no answer?[2J", "took its kernel 6.2 for the next start"}
	if !slices.Equal(said, want) || b.taken != 1 {
		t.Errorf("said %q, taken %d", said, b.taken)
	}
}

// greedyKernels is a machine that has another kernel at each look; its
// transfers hang until they are given up.
type greedyKernels struct {
	engine.VMBackend
	hang  bool
	takes []time.Time
	done  func()
}

func (b *greedyKernels) KernelNews(context.Context, string) (bool, error) { return true, nil }

func (b *greedyKernels) TakeKernel(ctx context.Context, _ string) (string, error) {
	if b.hang {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if b.takes = append(b.takes, time.Now()); len(b.takes) == 5 {
		b.done()
	}
	return "6.2", nil
}

// A machine cannot have the bridge hold its lock over and over.
func TestWatchKernelBacksOff(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b := &greedyKernels{done: cancel}
		watchKernel(ctx, b, &project.Project{Name: "p"}, func(string, ...any) {})
		for i, want := 1, 2*kernelEvery; i < len(b.takes); i, want = i+1, min(2*want, kernelMost) {
			if d := b.takes[i].Sub(b.takes[i-1]); d < want {
				t.Errorf("take %d after %v, want %v", i+1, d, want)
			}
		}
	})
}

// Nor can it hold up a stop for as long as a transfer may take.
func TestStopKernelBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		b := &greedyKernels{hang: true}
		takeBeforeStop(t.Context(), b, "vm")
		if d := time.Since(start); d > kernelStopWait {
			t.Errorf("a stop waited %v, want at most %v", d, kernelStopWait)
		}
	})
}
