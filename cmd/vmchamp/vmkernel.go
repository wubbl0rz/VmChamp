package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A vm's kernel after an update in it (engine's vmkernel.go): who takes it
// and what start and status say.

// When the bridge looks for a newer kernel: soon after a start, which may
// have made one the machine's package hook missed, then every kernelEvery.
var kernelFirst, kernelEvery = 20 * time.Second, 2 * time.Minute

// watchKernel takes a newer kernel out of p's running machine for its next
// start. The machine cannot ask for it, only have it there.
func watchKernel(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) {
	kt, ok := b.(engine.KernelTaker)
	if !ok {
		return
	}
	last := "" // an error is said once
	for wait := kernelFirst; ; wait = kernelEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		release, err := takeKernel(ctx, kt, p)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			if e := oneLogLine(err.Error()); e != last {
				last = e
				say("its newer kernel: %s", e)
			}
		case release != "":
			last = ""
			say("took its kernel %s for the next start", release)
		}
	}
}

// takeKernel asks without the machine lock and takes with it: a stop waits
// for the transfer only.
func takeKernel(ctx context.Context, kt engine.KernelTaker, p *project.Project) (string, error) {
	news, err := kt.KernelNews(ctx, p.VM())
	if err != nil || !news {
		return "", err
	}
	unlock, err := lockMachineBriefly(ctx, p)
	if err != nil {
		return "", nil // a start or stop, which wins
	}
	defer unlock()
	return kt.TakeKernel(ctx, p.VM())
}

// stopKernel takes a newer kernel out of m before it stops, for an update
// the bridge has not seen yet. A failure keeps no machine from stopping.
func stopKernel(ctx context.Context, t *ui.Task, m *engine.Machine) {
	kt, ok := engine.BackendOf(m).(engine.KernelTaker)
	if !ok || !m.Running() {
		return
	}
	if _, err := kt.TakeKernel(ctx, m.Name); err != nil {
		ui.Sub(t.Log(), "its newer kernel: %v", ui.Untrusted(err))
	}
}

// kernelStarted says what a boot of p's machine m made of the kernel that
// waited: before is what was known ahead of it.
func kernelStarted(t *ui.Task, p *project.Project, m *engine.Machine, before engine.KernelInfo) {
	now := engine.KernelOf(m)
	switch {
	case before.Next == "":
	case now.Next == before.Next && now.Late:
		t.Warn("%s", "the kernel "+now.Next+" did not get to a login in 2 minutes, started with "+now.Now+" · the next start tries it once more")
	case now.Next == "" && now.Failed == before.Next && now.Now == before.Now:
		t.Warn("%s", kernelFailedText(now)+ui.Aside(now.Console))
	case now.Next == "" && now.Now != before.Now:
		t.Print(func(w io.Writer) {
			fmt.Fprintf(w, "%s  %s\n", ui.Bold(p.Name), sizeChange("kernel", before.Now, now.Now, ""))
		})
	}
}

// kernelFailedText is of a kernel that did not boot or was refused.
func kernelFailedText(i engine.KernelInfo) string {
	if i.Refused != "" {
		return "the kernel " + i.Failed + " is refused, the machine keeps " + i.Now + ": " + i.Refused
	}
	return "the kernel " + i.Failed + " did not get to a login, the machine keeps " + i.Now
}

// kernelWaits says that p's running machine has a newer kernel for its next
// start.
func kernelWaits(t *ui.Task, p *project.Project, m *engine.Machine) {
	if l := kernelLine(engine.KernelOf(m), true, false); l != "" {
		t.Print(func(w io.Writer) { fmt.Fprintf(w, "%s  kernel %s\n", ui.Bold(p.Name), l) })
	}
}

// kernelLine is status's kernel: the one of the last boot and one that waits.
// Without --verbose only if one waits.
func kernelLine(i engine.KernelInfo, running, verbose bool) string {
	if i.Next != "" {
		when := " at the next start"
		if running {
			when = " after stop and start"
		}
		if i.Late {
			when += ", once more"
		}
		return i.Now + ui.Aside(i.Next+when)
	}
	if verbose {
		return i.Now
	}
	return ""
}

// kernelItems is status's warning of such a kernel.
func kernelItems(i engine.KernelInfo) []check.Item {
	if i.Failed == "" {
		return nil
	}
	it := check.Item{Status: check.Warn, Label: "kernel", Detail: strings.TrimPrefix(kernelFailedText(i), "the kernel ")}
	if i.Console != "" {
		it.Hint = "less " + shq.Word(i.Console) + " · its console"
	}
	return []check.Item{it}
}
