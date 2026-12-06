//go:build vmlive

package e2e

import (
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// statusBound is how long status may take with a running machine: a
// generous bound (it takes about 0.3 s, the isolation probe in the
// machine included); the times are logged.
const statusBound = 3 * time.Second

// TestStatusFast: status with a running machine (each backend of the
// run: a vm in network closed, its isolation probed; a container in
// filtered, its rules read) is fast and shows only the project: no
// other machine, no leftovers, no storage or tool lines; self status
// has the host's part (every section, also outside a project), and its
// JSON form under unattended.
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
				if !regexp.MustCompile(m.name + `\s+running`).MatchString(out) {
					t.Errorf("status does not say running:\n%s", indent(out))
				}
				want := map[string]string{"vm": `isolation\s+direct egress blocked`, "docker": `rules\s+\d+ rules?`, "podman": `rules\s+\d+ rules?`}[b]
				if !regexp.MustCompile(want).MatchString(out) || !regexp.MustCompile(`running · \w+ · Debian \d+ · image \S+ ago`).MatchString(out) {
					t.Errorf("status lacks %q or the image's age:\n%s", want, indent(out))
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
				// It may find problems of the host (exit 1): its report is there.
				for _, want := range []string{"vmchamp  ", "\nhost\n", "\nmachines\n", "\ndisk\n", m.name} {
					if !strings.Contains(out, want) {
						t.Errorf("self status --verbose lacks %q: %v\n%s", want, err, indent(out))
					}
				}
				// Outside any project too.
				if out := runAt(t, m, live.root, "self", "status", "--verbose"); !strings.Contains(out, "\nmachines\n") {
					t.Errorf("self status outside a project:\n%s", indent(out))
				}
				out, _ = m.run(t, cmdTimeout, "unattended", "self", "status")
				var r struct {
					Errors   int `json:"errors"`
					Sections []struct {
						Title string `json:"title"`
						Items []struct {
							Status string `json:"status"`
						} `json:"items"`
					} `json:"sections"`
				}
				if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Sections) < 5 {
					t.Errorf("unattended self status: %v\n%s", err, indent(out))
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
