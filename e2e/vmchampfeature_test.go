//go:build vmlive

package e2e

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// TestVmchampFeature is the feature vmchamp (vmchamp in a machine).
//
//   - refused: before anything is built. On vm alone it is refused with
//     what it needs ("docker or podman, or nested"), and nested stays
//     off: vmchamp switches nothing on. In a container machine
//     (VMCHAMP_LIVE_BACKENDS has docker) it is refused even with
//     podman: vm only (Podman there gets no /proc, PID namespace or
//     sysctls of its own, so no inner machine can run).
//   - vm-docker, vm-podman: a vm machine with features docker (podman)
//     and vmchamp: vmchamp on the PATH is the host's own guest binary
//     (a link to plan.GuestBin), and an inner `vmchamp start` on the
//     machine's Docker (rootless Podman) makes an inner container
//     machine that runs and has no bridge to the host.
//
// The inner machine is Debian on network internet: its first start
// builds a base inside (minutes).
func TestVmchampFeature(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		for _, b := range []string{"vm", "docker"} {
			if !slices.Contains(cfg.backends, b) {
				t.Logf("%s is not in %s", b, envBackends)
				continue
			}
			if b == "docker" {
				if why := engineReady(b); why != "" {
					t.Logf("%s: %s", b, why)
					continue
				}
			}
			if b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK, as vm-docker
					t.Logf("vm: /dev/kvm: %v", err)
					continue
				}
			}
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "vcr"})
			m.setSetting(t, "features", "vmchamp")
			// Refused naming the feature and what it lacks (the wording:
			// internal/settings/requires_needs_test.go), before any
			// machine is made.
			words := []string{"vmchamp", "nested"}
			if b == "docker" {
				m.setSetting(t, "features", "podman,vmchamp")
				words = []string{"vmchamp", "container"}
			}
			out, err := m.run(t, cmdTimeout, "start", "--detach")
			wantRefused(t, "features=vmchamp on "+b, out, err, words...)
			if st := m.statusJSON(t); st.State != "none" {
				t.Errorf("features=vmchamp on %s: refused, but the machine is %q", b, st.State)
			}
			if strings.Contains(m.settingsText(t), "nested = true") {
				t.Errorf("%s: nested switched on", b)
			}
		}
	})
	for _, eng := range []string{"docker", "podman"} {
		t.Run("vm-"+eng, func(t *testing.T) {
			if !slices.Contains(cfg.backends, "vm") {
				t.Skipf("vm is not in %s", envBackends)
			}
			if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
				t.Skipf("/dev/kvm: %v", err)
			}
			t.Parallel() // both at once: 3 GiB each
			m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "vc" + eng[:1], network: "internet"})
			m.setSetting(t, "features", eng+",vmchamp")
			m.setSetting(t, "memory", "3072")
			m.setSetting(t, "disk", "30")
			innerStory(t, m)
		})
	}
}

// innerSettings writes the settings of an inner project ~/inner (a
// container machine "inner", Debian, network internet) in the machine,
// where its vmchamp looks for them.
const innerSettings = `set -e; mkdir -p ~/inner; cd ~/inner
k=inner-$(printf %s "$PWD" | sha256sum | cut -c1-8)
mkdir -p ~/.config/vmchamp/projects
printf '%s\n' 'name = "inner"' 'distro = "debian"' 'backend = "container"' 'network = "internet"' 'ssh_agent = false' 'clone = false' > ~/.config/vmchamp/projects/$k.toml`

// innerStory starts m (its features with vmchamp), checks that vmchamp
// there is the host's guest binary, and starts, uses and removes an
// inner container machine with it.
func innerStory(t *testing.T, m *machine) {
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: start with features %v", m.name, time.Since(t0).Round(time.Second))
	got := m.sh(t, "command -v vmchamp; readlink /usr/local/bin/vmchamp; cmp "+plan.GuestBin+" \"$(command -v vmchamp)\" && echo same")
	if want := "/usr/local/bin/vmchamp\n" + plan.GuestBin + "\nsame\n"; got != want {
		t.Errorf("vmchamp in the machine:\n%s", indent(got))
	}
	m.sh(t, innerSettings)
	t1 := time.Now()
	out, err := m.ssh(t, buildTimeout, "cd ~/inner && vmchamp start --detach --yes </dev/null 2>&1")
	t.Logf("%s: inner start (builds its base) %v:\n%s", m.name, time.Since(t1).Round(time.Second), indent(out))
	if err != nil {
		t.Fatalf("inner start: %v", err)
	}
	stOut := m.sh(t, "cd ~/inner && vmchamp unattended status 2>/dev/null")
	if st := parseState(t, m, stOut); st.Name != "inner" || st.State != "running" {
		t.Errorf("inner status:\n%s", indent(stOut))
	}
	in := m.sh(t, "ssh "+runcfg.Alias("inner")+" 'cat /etc/vmchamp/machine; . /etc/os-release; echo $ID'")
	if !strings.Contains(in, "name=inner\n") || !strings.Contains(in, "kind=container\n") || !strings.HasSuffix(in, "debian\n") {
		t.Errorf("in the inner machine:\n%s", indent(in))
	}
	// No bridge from an inner machine to the host: its helpers talk to
	// the vmchamp in this machine at most, which has no clipboard.
	out, err = m.ssh(t, sshTimeout, "echo x | ssh "+runcfg.Alias("inner")+" vmchamp-copy 2>&1")
	if err == nil || !hasWords(out, "display") {
		t.Errorf("vmchamp-copy in the inner machine: %v\n%s", err, indent(out))
	}
	out, err = m.ssh(t, cmdTimeout, "cd ~/inner && vmchamp rm --yes </dev/null 2>&1")
	t.Logf("%s: inner rm: %v\n%s", m.name, err, indent(out))
	rmAndCheck(t, m)
}

// settingsText is m's settings file.
func (m *machine) settingsText(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile(m.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
