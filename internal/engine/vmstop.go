package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// vmAskTimeout bounds the wait for the guest to take the power-off over ssh,
// before the power button; vmSyncTimeout the one for guestSync.
const (
	vmAskTimeout  = 5 * time.Second
	vmSyncTimeout = 10 * time.Second
)

// vmStop is vmPowerOff of a guest that only the power button reaches.
func vmStop(ctx context.Context, runtimeDir string, timeout time.Duration) error {
	_, err := vmPowerOff(ctx, runtimeDir, timeout, nil)
	return err
}

// vmPowerOff powers the guest down up to timeout (not at all a guest that does
// not run), then quit, SIGTERM, SIGKILL; then ends the helpers and removes the
// runtime dir. ask, if not nil, has the guest's systemd power off; the power
// button is pressed only as long as that fails (both every 5 s), since what
// runs in the guest may take the button for itself, as Plasma does. cut tells
// whether the guest was still shutting down when the time was up.
func vmPowerOff(ctx context.Context, runtimeDir string, timeout time.Duration, ask func(context.Context) error) (cut bool, err error) {
	defer vmCleanup(runtimeDir)
	pid, ok := vmAlive(runtimeDir)
	if !ok {
		return false, nil
	}
	p, ok := openVM(pid, runtimeDir)
	if !ok {
		return false, nil
	}
	defer p.close()
	call := func(f func(context.Context, string) error) error {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return f(c, runtimeDir)
	}
	// A guest that does not run (QEMU paused it after a failed disk write,
	// it is paused, it crashed) cannot shut down: no grace time for it. One
	// that sleeps is woken for it.
	var st string
	call(func(c context.Context, run string) (err error) { st, err = hyper.status(c, run); return })
	switch st {
	case "", "running":
	case "suspended":
		call(hyper.wakeup)
	default:
		timeout = 0
	}
	asked := func() bool {
		if ask == nil {
			return false
		}
		c, cancel := context.WithTimeout(ctx, vmAskTimeout)
		defer cancel()
		return ask(c) == nil
	}
	end := time.Now().Add(timeout)
	// A press before the guest's logind is up gets lost, so press again.
	for pressed, taken := false, false; time.Until(end) > 0 && ctx.Err() == nil; {
		if taken = taken || asked(); !taken {
			if call(hyper.powerdown) != nil {
				// No answer: the vm may just have ended, powered off.
				if pressed && p.wait(time.Second) {
					return false, nil
				}
				break
			}
			pressed = true
		}
		if p.wait(min(5*time.Second, max(0, time.Until(end)))) {
			return false, nil
		}
	}
	cut = timeout > 0 && time.Until(end) <= 0
	if call(hyper.quit) == nil && p.wait(5*time.Second) {
		return cut, nil
	}
	p.kill(5 * time.Second)
	if !p.wait(0) {
		return cut, fmt.Errorf("%s %d does not end", hyper.name(), pid)
	}
	return cut, nil
}

// stopTarget is root's ssh of the machine in dir, nil if there is none to ask.
func stopTarget(dir string) *SSHTarget {
	s, err := loadVMState(dir)
	if err != nil || s == nil {
		return nil
	}
	t, err := targetOf(s)
	if err != nil {
		return nil
	}
	return t
}

// poweroffCommand asks systemd itself, not logind as systemctl poweroff does:
// there a program's inhibitor may refuse it (block; since systemd 257 to root
// too) or hold it up (delay). The mode is logind's own, so a power button
// pressed besides finds the same job. It returns once systemd has taken it.
var poweroffCommand = []string{"systemctl", "start", "poweroff.target", "--job-mode=replace-irreversibly", "--no-block"}

// guestPoweroff has the machine of t power off; an error if it did not take it.
func guestPoweroff(ctx context.Context, t *SSHTarget) error {
	return SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: poweroffCommand, Stdout: io.Discard, Stderr: io.Discard}})
}

// syncScript has the kernel write out what it holds for each file system but
// the machine's own disk (whose major:minor is that of /; overlays are on it),
// so also pages written through mmap. It fails where that is not certain:
// before Linux 5.15 a virtiofs share does not wait for the writes under way.
const syncScript = `v=$(uname -r); a=${v%%.*}; b=${v#*.}; b=${b%%[!0-9]*}
[ "$a" -gt 5 ] || { [ "$a" -eq 5 ] && [ "$b" -ge 15 ]; } || exit 1
while read -r _ _ dev _ dir _; do [ "$dir" != / ] || root=$dev; done < /proc/self/mountinfo
r=0
while read -r _ _ dev _ dir rest; do
	[ "$dev" != "$root" ] || continue
	case $rest in *" - autofs "*|*" - overlay "*) continue ;; esac
	sync -f "$(printf '%b' "$dir")" 2>/dev/null && continue
	case $rest in *" - virtiofs "*|*" - nfs"*) r=1 ;; esac
done < /proc/self/mountinfo
exit $r`

// guestSync has the machine of t write out what it holds for the host.
func guestSync(ctx context.Context, t *SSHTarget) error {
	ctx, cancel := context.WithTimeout(ctx, vmSyncTimeout)
	defer cancel()
	return SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", syncScript}, Stdout: io.Discard, Stderr: io.Discard}})
}

// stopJobRE is systemd's line on the console while it waits for a unit to end:
// "[ *** ] (1 of 2) Job NAME.service/stop running (20s / 1min 30s)", in older
// ones "A stop job is running for DESCRIPTION (20s / 1min 30s)". With several
// it shows one after the other.
var stopJobRE = regexp.MustCompile(`(?:\(\d+ of (\d+)\) )?(?:A stop job is running for ([^\r\n]+?)|Job ([^\s/]+)/stop running) \(\d`)

// stopJobs are the units the console log file path says systemd waited for
// last, as the machine wrote them.
func stopJobs(path string) []string {
	b, err := fileTail(path, 8<<10)
	if err != nil {
		return nil
	}
	var jobs []string
	n := 0
	for _, m := range slices.Backward(stopJobRE.FindAllStringSubmatch(string(b), -1)) {
		if n == 0 {
			n, _ = strconv.Atoi(m[1])
			n = min(max(n, 1), 3)
		}
		if job := ui.Clean(m[2] + m[3]); job != "" && !slices.Contains(jobs, job) {
			jobs = append(jobs, job)
		}
		if len(jobs) == n {
			break
		}
	}
	return jobs
}

// cutText says that a vm did not shut down within d and was ended.
func cutText(d time.Duration, jobs []string) string {
	s := "the machine did not shut down in " + ui.Dur(d) + ", ended it"
	if len(jobs) > 0 {
		s += ui.Aside("it still waited for " + strings.Join(jobs, ", "))
	}
	return s
}

// fileTail is the last up to n bytes of a file.
func fileTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, fi.Size()-n)
	b := make([]byte, fi.Size()-off)
	m, err := f.ReadAt(b, off)
	if errors.Is(err, io.EOF) { // cut meanwhile
		err = nil
	}
	return b[:m], err
}
