//go:build vmlive

package e2e

import (
	"context"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// statusBound is a generous bound on status with a running machine (~0.3s typical).
const statusBound = 3 * time.Second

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
			st.check("status", func(t *testing.T) {
				var times []time.Duration
				var out string
				for range 3 {
					t0 := time.Now()
					o, err := m.run(t, cmdTimeout, "status")
					times = append(times, time.Since(t0))
					if err != nil {
						t.Errorf("status: %v\n%s", err, indent(o))
					}
					out = o
				}
				slices.Sort(times)
				t.Logf("%s status: %v (median of %v)", b, times[1].Round(time.Millisecond), times)
				if times[1] > statusBound {
					t.Errorf("status took %v (median), want under %v", times[1], statusBound)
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
