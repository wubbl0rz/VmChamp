package guest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Reclaimd is `vmchamp internal reclaimd`: proactive reclaim of the guest's idle
// page cache. The pages the guest frees go back to the host by free page
// reporting (the virtio-balloon of a vm machine), but the guest frees
// little by itself: its page cache grows until its memory is full, so
// the host would keep all of it. Every Interval Reclaimd asks the root
// cgroup to reclaim (memory.reclaim; MGLRU takes the oldest first) a
// step, min(StepPct of the memory, the cache above FloorPct of it):
//
//   - a round where memory is under pressure (PSI memory some avg10 above
//     PSIMax) is skipped;
//   - more file refaults (workingset_refault_file: pages read again soon
//     after they were reclaimed) than RefaultMax pages in a round mean it
//     hit the working set: it backs off for Cooldown.
//
// Anonymous memory is the guest's own business: it gives it back when it
// frees it.
type Reclaimd struct {
	Interval, Cooldown time.Duration
	StepPct, FloorPct  int
	PSIMax             float64 // percent
	RefaultMax         uint64  // pages per round
}

// DefaultReclaimd is what the unit runs.
var DefaultReclaimd = Reclaimd{
	Interval: 10 * time.Second, Cooldown: 300 * time.Second,
	StepPct: 2, FloorPct: 5, PSIMax: 0.1, RefaultMax: 256,
}

// The files Reclaimd reads and writes, under Root.
const (
	memReclaimFile = "/sys/fs/cgroup/memory.reclaim"
	meminfoFile    = "/proc/meminfo"
	vmstatFile     = "/proc/vmstat"
	psiMemoryFile  = "/proc/pressure/memory"
)

// reclaimState is what Reclaimd keeps between rounds.
type reclaimState struct {
	refaults  uint64 // workingset_refault_file after the last round
	reclaimed uint64 // KiB asked for in all, for the log
}

// roundResult is what one round did: reclaimed n KiB (0: nothing), and
// how long to wait for the next one.
type roundResult struct {
	n    uint64
	wait time.Duration
	why  string // why nothing was reclaimed, "" if something was
}

// round is one round of r: it reads the counters and, unless pressure,
// refaults or a small cache say no, writes to memory.reclaim.
func (r Reclaimd) round(st *reclaimState) (roundResult, error) {
	ref, err := vmstatValue("workingset_refault_file")
	if err != nil {
		return roundResult{wait: r.Interval}, err
	}
	d := ref - min(ref, st.refaults)
	st.refaults = ref
	if d > r.RefaultMax {
		return roundResult{wait: r.Cooldown, why: fmt.Sprintf("%d pages refaulted: backing off for %s", d, r.Cooldown)}, nil
	}
	psi, err := psiSomeAvg10()
	if err != nil {
		return roundResult{wait: r.Interval}, err
	}
	if psi > r.PSIMax {
		return roundResult{wait: r.Interval, why: fmt.Sprintf("memory pressure %.2f%%", psi)}, nil
	}
	mi, err := meminfo()
	if err != nil {
		return roundResult{wait: r.Interval}, err
	}
	total := mi["MemTotal"]
	cache := mi["Active(file)"] + mi["Inactive(file)"]
	floor := total * uint64(r.FloorPct) / 100
	if total == 0 || cache <= floor {
		return roundResult{wait: r.Interval, why: "little cache"}, nil
	}
	n := min(total*uint64(r.StepPct)/100, cache-floor)
	if n == 0 {
		return roundResult{wait: r.Interval, why: "little cache"}, nil
	}
	// It fails (EAGAIN) when it reclaimed less than asked: no matter.
	werr := os.WriteFile(path(memReclaimFile), []byte(strconv.FormatUint(n, 10)+"K"), 0)
	if werr != nil && !errors.Is(werr, os.ErrNotExist) && !errors.Is(werr, os.ErrPermission) {
		werr = nil
	}
	// What refaults from here on counts for the next round.
	if ref, err := vmstatValue("workingset_refault_file"); err == nil {
		st.refaults = ref
	}
	if werr != nil {
		return roundResult{wait: r.Interval}, werr
	}
	st.reclaimed += n
	return roundResult{n: n, wait: r.Interval}, nil
}

// Run runs rounds until ctx ends. It says on out when it backs off and,
// every logEvery, what it reclaimed; a round that fails is retried, 10
// failing in a row end it.
func (r Reclaimd) Run(ctx context.Context, out io.Writer) error {
	const logEvery = 10 * time.Minute
	if _, err := os.Stat(path(memReclaimFile)); err != nil {
		return fmt.Errorf("no cgroup v2 memory.reclaim: %w", err)
	}
	fmt.Fprintf(out, "reclaimd: every %s up to %d%% of the memory, keeping %d%% as cache\n", r.Interval, r.StepPct, r.FloorPct)
	var st reclaimState
	st.refaults, _ = vmstatValue("workingset_refault_file")
	fails := 0
	lastLog, lastLogged := time.Now(), uint64(0)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(r.Interval):
		}
		res, err := r.round(&st)
		if err != nil {
			fails++
			fmt.Fprintf(out, "reclaimd: %v\n", err)
			if fails >= 10 {
				return err
			}
		} else {
			fails = 0
		}
		if res.wait > r.Interval {
			fmt.Fprintf(out, "reclaimd: %s\n", res.why)
		}
		if time.Since(lastLog) >= logEvery && st.reclaimed != lastLogged {
			fmt.Fprintf(out, "reclaimd: %d MiB reclaimed in the last %s\n", (st.reclaimed-lastLogged)>>10, time.Since(lastLog).Round(time.Minute))
			lastLog, lastLogged = time.Now(), st.reclaimed
		}
		if w := res.wait - r.Interval; w > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(w):
			}
			// What refaulted while it waited does not count.
			st.refaults, _ = vmstatValue("workingset_refault_file")
		}
	}
}

// meminfo is /proc/meminfo in KiB, by name.
func meminfo() (map[string]uint64, error) {
	b, err := os.ReadFile(path(meminfoFile))
	if err != nil {
		return nil, err
	}
	m := map[string]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		if n, err := strconv.ParseUint(f[0], 10, 64); err == nil {
			m[k] = n
		}
	}
	return m, nil
}

// vmstatValue is the counter name of /proc/vmstat.
func vmstatValue(name string) (uint64, error) {
	b, err := os.ReadFile(path(vmstatFile))
	if err != nil {
		return 0, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), name+" "); ok {
			return strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, fmt.Errorf("%s: no %s", vmstatFile, name)
}

// psiSomeAvg10 is avg10 of the "some" line of /proc/pressure/memory, in
// percent.
func psiSomeAvg10() (float64, error) {
	b, err := os.ReadFile(path(psiMemoryFile))
	if err != nil {
		return 0, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "some ")
		if !ok {
			continue
		}
		for _, f := range strings.Fields(rest) {
			if v, ok := strings.CutPrefix(f, "avg10="); ok {
				return strconv.ParseFloat(v, 64)
			}
		}
	}
	return 0, fmt.Errorf("%s: no some avg10", psiMemoryFile)
}
