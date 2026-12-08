//go:build vmlive

package e2e

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestFeatureMachine is one machine per distro and backend with the
// features most projects take: build, mise and podman, on vm docker too
// (vm only). The distros: each of VMCHAMP_LIVE_DISTROS on vm and on
// docker; on podman (Podman's engine, the same code as Docker's) only
// hostSideDistro, and alma8's refusal. The backends run at once, beside
// TestVM and TestContainer; VMCHAMP_LIVE_PARALLEL distros of each at
// once, VMCHAMP_LIVE_MACHINES the cap on machines.
//
// On the machine: gcc, g++ and make compile (the distro's own set: dnf
// groups on Fedora and EL), mise is active in an interactive bash;
// vmchamp-info lists the features and the others as available, and
// there is no vmchamp-install (features come only from the setting).
// podmanChecks (rootless Podman as the user: hello-world, a container
// with /work and the internet, the storage on the machine's disk, its
// volume gone with rm); on vm dockerChecks (Docker's docker beside
// Podman, docker0's network) and last bashrcRepair (the prompt and mise
// in bash -i, the package manager's hook, bash updates). Where start
// refuses podman (podmanRefused: a rootless Podman engine, alma8 in a
// container machine) it checks the refusal, before any build, and
// takes build and mise only. On alma8's vm start refuses docker and
// podman together (podman's unfit: EL 8's podman needs runc, Docker's
// containerd.io refuses it), before any build: it checks the refusal
// and takes podman without docker (no dockerChecks there). On
// hostSideDistro's vm the project's
// first filter add first (featureSuggestions: the rules file with
// mise's suggestion).
func TestFeatureMachine(t *testing.T) {
	type cell struct {
		b       string
		distros []*plan.Distro
	}
	var cells []cell
	for _, b := range []string{"vm", "docker", "podman"} {
		if !slices.Contains(cfg.backends, b) {
			continue
		}
		ds := cfg.distros
		if b == "podman" {
			ds = []*plan.Distro{hostSideDistro()}
			if al8 := plan.DistroByName("alma8"); al8 != nil && slices.Contains(cfg.distros, al8) && al8 != ds[0] {
				ds = append(ds, al8) // its refusal only
			}
		}
		if b == "vm" {
			for _, d := range ds {
				holdBase(d)
			}
		}
		cells = append(cells, cell{b, ds})
	}
	if len(cells) == 0 {
		t.Skipf("none of vm, docker and podman is in %s", envBackends)
	}
	t.Parallel()
	for _, c := range cells {
		t.Run(c.b, func(t *testing.T) {
			if c.b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
					for _, d := range c.distros {
						dropBase(d, "")
					}
					t.Skipf("/dev/kvm: %v", err)
				}
			} else if why := engineReady(c.b); why != "" {
				t.Skipf("%s: %s", c.b, why)
			}
			t.Parallel()
			sem := make(chan struct{}, cfg.parallel)
			for _, d := range c.distros {
				t.Run(d.Name, func(t *testing.T) {
					t.Parallel()
					sem <- struct{}{}
					defer func() { <-sem }()
					busy(t)
					if c.b == "vm" {
						var base string
						defer func() { dropBase(d, base) }()
						featureMachineStory(t, c.b, d, &base)
						return
					}
					featureMachineStory(t, c.b, d, nil)
				})
			}
		})
	}
}

// featureMachineStory is TestFeatureMachine's on backend b and distro
// d; a vm's base disk into base.
func featureMachineStory(t *testing.T, b string, d *plan.Distro, base *string) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "fm", network: "internet"})
	if b == "vm" && d == hostSideDistro() {
		m.setSetting(t, "features", "build,mise")
		featureSuggestions(t, m)
	}
	features := []string{"build", "mise", "podman"}
	docker := b == "vm"
	if docker {
		features = append(features, "docker")
	}
	if docker && d.Name == "alma8" {
		m.setSetting(t, "features", strings.Join(features, ","))
		out, err := m.run(t, time.Minute, "start", "--detach")
		wantRefused(t, "start with podman and docker on alma8", out, err, "podman", "docker", "alma8")
		if st := m.statusJSON(t); st.State != "none" {
			t.Errorf("a machine (%s) after the refused start", st.State)
		}
		docker, features = false, []string{"build", "mise", "podman"}
	}
	podman := true
	if why := podmanRefused(b, d); why != "" {
		m.setSetting(t, "features", strings.Join(features, ","))
		podmanRefusal(t, m, why)
		if b == "podman" && d != hostSideDistro() {
			return // alma8 on Podman: the refusal only
		}
		podman, features = false, []string{"build", "mise"}
	}
	m.setSetting(t, "features", strings.Join(features, ","))
	installProbe(t, m)
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("start", func(t *testing.T) {
		t0 := time.Now()
		out := m.start(t, buildTimeout)
		t.Logf("%s on %s: start with features=%s %v", d.Name, b, strings.Join(features, ","), time.Since(t0).Round(time.Second))
		installedOrCached(t, m, out, strings.Join(features, " "))
		if base != nil {
			*base = baseOf(m)
		}
	}) {
		return
	}
	st.check("build", func(t *testing.T) {
		if out, err := m.ssh(t, sshTimeout, "gcc --version && g++ --version && make --version && echo 'int main(void){return 0;}' > /tmp/t.c && gcc -o /tmp/t /tmp/t.c && /tmp/t && echo compiled"); err != nil || !strings.Contains(out, "compiled") {
			t.Errorf("build: %v\n%s", err, indent(tail(out, 20)))
		}
	})
	st.check("mise", func(t *testing.T) {
		if out, err := m.ssh(t, sshTimeout, "mise --version && bash -ic 'echo shell=$MISE_SHELL' 2>/dev/null"); err != nil || !strings.Contains(out, "shell=bash") {
			diag, _ := m.ssh(t, sshTimeout, "ls -la ~ /etc/vmchamp/bash.d; tail -n 3 /etc/bash.bashrc /etc/profile.d/vmchamp.sh; bash -ic 'echo shell=$MISE_SHELL; type mise' 2>&1; bash -xic true 2>&1 | tail -n 30")
			t.Errorf("mise, active in an interactive bash: %v\n%s\n%s", err, indent(out), indent(diag))
		}
	})
	st.check("info", func(t *testing.T) {
		in := m.infoJSON(t)
		// kind as the settings' backend; engine the container's.
		wantEngine := b
		if b == "vm" {
			wantEngine = ""
		}
		if in.Kind != m.engineBackend() || in.Engine != wantEngine {
			t.Errorf("vmchamp-info --json: kind %q, engine %q; want %q, %q", in.Kind, in.Engine, m.engineBackend(), wantEngine)
		}
		for _, f := range features {
			if !slices.Contains(in.Features, f) {
				t.Errorf("vmchamp-info --json: features %q lack %s", in.Features, f)
			}
		}
		if len(in.Available) == 0 {
			t.Errorf("vmchamp-info --json: no features available (vmchamp features add on the host)")
		}
		if out, err := m.ssh(t, sshTimeout, "command -v vmchamp-install || echo no-install"); err != nil || strings.TrimSpace(out) != "no-install" {
			t.Errorf("vmchamp-install in the machine: %v\n%s", err, indent(out))
		}
	})
	var vol string
	if podman {
		st.check("podman", func(t *testing.T) { vol = podmanChecks(t, m, docker) })
	}
	if docker {
		st.check("docker", func(t *testing.T) { dockerChecks(t, m) })
	}
	if b == "vm" {
		st.check("bashrc-repair", func(t *testing.T) { bashrcRepair(t, m) })
	}
	st.step("rm", func(t *testing.T) {
		rmAndCheck(t, m)
		if vol != "" {
			if out, err := engineCmd(b, 30*time.Second, "volume", "inspect", vol); err == nil {
				t.Errorf("the storage volume %s is still there after rm:\n%s", vol, indent(out))
			}
		}
	})
}
