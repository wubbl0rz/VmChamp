//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// statusBound is a generous bound on status with a running machine (~0.3s typical).
const statusBound = 3 * time.Second

// calmWait is how long TestStatusFast waits for a host with a free CPU: on a
// busy one status took 4 to 8 s for the load alone.
const calmWait = 10 * time.Minute

// TestStatusFast: status with a running machine (vm closed, container
// filtered) is fast and shows only the project; self status has the
// host's part, also outside a project, and in JSON under unattended.
func TestStatusFast(t *testing.T) {
	var backends []string
	for _, b := range cfg.backends {
		if b == "vm" && syscall.Access("/dev/kvm", 6) != nil { // R_OK|W_OK
			continue
		}
		backends = append(backends, b)
	}
	if len(backends) == 0 {
		t.Skip("no backend to run a machine on")
	}
	for _, b := range backends {
		t.Run(b, func(t *testing.T) {
			t.Parallel()
			network := "filtered"
			if b == "vm" {
				network = "closed"
			}
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "sf", network: network})
			st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
			if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
				return
			}
			st.check("time", func(t *testing.T) {
				if load := waitCalm(calmWait); load != "" {
					t.Skipf("no free CPU for %v (load %s, %d CPUs): a time says nothing", calmWait, load, runtime.NumCPU())
				}
				var times []time.Duration
				for range 3 {
					t0 := time.Now()
					if o, err := m.run(t, cmdTimeout, "status"); err != nil {
						t.Errorf("status: %v\n%s", err, indent(o))
					}
					times = append(times, time.Since(t0))
				}
				slices.Sort(times)
				t.Logf("%s status: %v (median of %v)", b, times[1].Round(time.Millisecond), times)
				if times[1] > statusBound {
					t.Errorf("status took %v (median), want under %v", times[1], statusBound)
				}
			})
			st.check("status", func(t *testing.T) {
				out, err := m.run(t, cmdTimeout, "status")
				if err != nil {
					t.Errorf("status: %v\n%s", err, indent(out))
				}
				// Keywords only (wording: cmd/vmchamp's tests). In closed a
				// leak would make the isolation line an error.
				if !hasWords(out, m.name, "running", "image") || !regexp.MustCompile(`\bDebian \d+`).MatchString(out) {
					t.Errorf("status lacks the machine running, its distro or image:\n%s", indent(out))
				}
				want := map[string]string{"vm": "isolation", "docker": "rules", "podman": "rules"}[b]
				if !hasWords(out, want) || hasTag(out, "error") {
					t.Errorf("status lacks %q, or has an error:\n%s", want, indent(out))
				}
				for _, not := range []string{"leftovers", "storage", "version"} {
					if strings.Contains(out, not) {
						t.Errorf("status shows %q (self status's):\n%s", not, indent(out))
					}
				}
				live.mu.Lock()
				for _, o := range live.machines {
					if o != m && strings.Contains(out, o.name) {
						t.Errorf("status names another machine, %s:\n%s", o.name, indent(out))
					}
				}
				live.mu.Unlock()
			})
			st.check("self status", func(t *testing.T) {
				t0 := time.Now()
				out, err := m.run(t, cmdTimeout, "self", "status", "--verbose")
				t.Logf("%s self status --verbose: %v", b, time.Since(t0).Round(time.Millisecond))
				// Exit may be 1 for host problems; the report is there.
				if !hasWords(out, "vmchamp", "host", "machines", m.name) {
					t.Errorf("self status --verbose lacks a section or %s: %v\n%s", m.name, err, indent(out))
				}
				// Outside any project too.
				if out := runAt(t, m, live.root, "self", "status", "--verbose"); !hasWords(out, "machines") {
					t.Errorf("self status outside a project:\n%s", indent(out))
				}
				r := m.selfJSON(t)
				var titles []string
				for _, s := range r.Sections {
					titles = append(titles, s.Title)
				}
				if len(r.Sections) < 5 || !slices.Contains(titles, "host") || !slices.Contains(titles, "machines") {
					t.Errorf("unattended self status: sections %q", titles)
				}
			})
		})
	}
}

// waitCalm waits until the host's load is below its number of CPUs, at most
// max: "" then, else the last load.
func waitCalm(max time.Duration) string {
	for end := time.Now().Add(max); ; time.Sleep(5 * time.Second) {
		b, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return "" // not known: measure
		}
		one, _, _ := strings.Cut(string(b), " ")
		if l, err := strconv.ParseFloat(one, 64); err != nil || l < float64(runtime.NumCPU()) {
			return ""
		}
		if time.Now().After(end) {
			return one
		}
	}
}

// runAt runs vmchamp args with m's environment in dir, its output.
func runAt(t *testing.T, m *machine, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.bin, args...)
	cmd.Dir, cmd.Env = dir, m.env
	out, err := cmd.CombinedOutput()
	t.Logf("vmchamp %s in %s: %v", strings.Join(args, " "), dir, err)
	return clean(string(out))
}
