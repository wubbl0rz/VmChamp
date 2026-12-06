//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestFeatures is the setting features= on each backend (Debian): the
// first project with features=build builds the cached layer, a second
// with the same takes it (faster), one with other features makes
// another; a vm's disk is a qcow2 chain (machine → layer → base) with
// a small machine disk; a user's feature that writes into /root fails
// its layer; rm leaves a layer machines are on.
func TestFeatures(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			featuresStory(t, b, plan.Debian)
		})
	}
}

// TestFeaturesBuildMise is the features build and mise on each distro
// of VMCHAMP_LIVE_DISTROS and each backend: features=build,mise makes
// the machine; gcc, g++ and make there (the distro's own set: dnf
// groups on Fedora and EL), mise active in an interactive bash;
// vmchamp-info lists them and the others as available; the machine
// has no vmchamp-install (features come only from the setting).
func TestFeaturesBuildMise(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			sem := make(chan struct{}, cfg.parallel)
			for _, d := range cfg.distros {
				t.Run(d.Name, func(t *testing.T) {
					t.Parallel()
					sem <- struct{}{}
					defer func() { <-sem }()
					buildMiseStory(t, b, d)
				})
			}
		})
	}
}

// pkgInstall is a shell command that installs pkg with the machine's
// package manager, as the user with sudo.
func pkgInstall(pkg string) string {
	return `if command -v apt-get >/dev/null; then sudo apt-get update -q && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q ` + pkg +
		`; elif command -v dnf >/dev/null; then sudo dnf install -y -q ` + pkg +
		`; else sudo pacman -Syu --needed --noconfirm ` + pkg + `; fi`
}

func buildMiseStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "bm"})
	m.setSetting(t, "features", "build,mise")
	featureSuggestions(t, m)
	t0 := time.Now()
	out := m.start(t, buildTimeout)
	t.Logf("%s on %s: start with features=build,mise %v", d.Name, b, time.Since(t0).Round(time.Second))
	installedOrCached(t, m, out, "build mise")
	if out, err := m.ssh(t, sshTimeout, "gcc --version && g++ --version && make --version && echo 'int main(void){return 0;}' > /tmp/t.c && gcc -o /tmp/t /tmp/t.c && /tmp/t && echo compiled"); err != nil || !strings.Contains(out, "compiled") {
		t.Errorf("build: %v\n%s", err, indent(tail(out, 20)))
	}
	if out, err := m.ssh(t, sshTimeout, "mise --version && bash -ic 'echo shell=$MISE_SHELL' 2>/dev/null"); err != nil || !strings.Contains(out, "shell=bash") {
		diag, _ := m.ssh(t, sshTimeout, "ls -la ~ /etc/vmchamp/bash.d; tail -n 3 /etc/bash.bashrc /etc/profile.d/vmchamp.sh; bash -ic 'echo shell=$MISE_SHELL; type mise' 2>&1; bash -xic true 2>&1 | tail -n 30")
		t.Errorf("mise, active in an interactive bash: %v\n%s\n%s", err, indent(out), indent(diag))
	}
	if out, err := m.ssh(t, sshTimeout, "vmchamp-info; command -v vmchamp-install || echo no-install"); err != nil ||
		!regexp.MustCompile(`(?m)^\s+features\s+build mise$`).MatchString(out) || !strings.Contains(out, "more via vmchamp setup on the host") ||
		!strings.Contains(out, "docker") || !strings.Contains(out, "no-install") {
		t.Errorf("vmchamp-info (features, available), no vmchamp-install: %v\n%s", err, indent(out))
	}
	rmAndCheck(t, m)
}

// featureSuggestions: m's project (features=build,mise, no rules file
// yet, no machine needed) gets a new rules file from its first filter
// add with the distro's group and mise's suggestion commented out;
// with that rule removed again (nothing allowed) vmchamp filter says
// mise suggests its line.
func featureSuggestions(t *testing.T, m *machine) {
	t.Helper()
	if _, err := os.Stat(m.rulesFile()); err == nil {
		t.Fatalf("%s has a rules file before filter add", m.name)
	}
	m.must(t, cmdTimeout, "filter", "add", "allow", "ip/tcp", "192.0.2.1/32:22")
	m.must(t, cmdTimeout, "filter", "rm", "allow", "ip/tcp", "192.0.2.1/32:22")
	b, err := os.ReadFile(m.rulesFile())
	dg := distroGroup(m.distro)
	for _, w := range []string{"\n# allow name/https " + dg + ":@https ", "\n# allow name/https @mise:@https ", "# feature mise: "} {
		if err != nil || !strings.Contains(string(b), w) {
			t.Errorf("the new rules file of a machine with features=build,mise lacks %q: %v\n%s", w, err, indent(string(b)))
		}
	}
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !strings.Contains(out, "feature mise suggests a rule\n  vmchamp filter add --note \"feature mise: ") || !strings.Contains(out, `" allow name/https @mise:@https`) || !strings.Contains(out, "hint: no rules yet") {
		t.Errorf("filter of a machine with features=build,mise and no rules: %v\n%s", err, indent(out))
	}
}

// userFeatureFile writes the user's feature name into the run's
// ~/.config/vmchamp/features.
func userFeatureFile(t *testing.T, name, manifest string) {
	t.Helper()
	dir := filepath.Join(live.config, "vmchamp", "features")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func featuresStory(t *testing.T, b string, d *plan.Distro) {
	// A user's feature that writes where the host's home is mounted:
	// the guard. And one that is fine, which every machine gets.
	userFeatureFile(t, "f3bad"+b, "summary = \"writes into root's home\"\nscript = { default = \"touch /root/.vmchamp-feature-was-here\" }\n")
	userFeatureFile(t, "f3tree", "summary = \"tree\"\npackages = { default = [\"tree\"] }\n")

	first := newMachine(t, machineOpts{backend: b, distro: d, role: "fa"})
	first.setSetting(t, "features", "build")
	t0 := time.Now()
	out := first.start(t, buildTimeout)
	firstTook := time.Since(t0)
	installedOrCached(t, first, out, "build")
	if got := first.sh(t, "gcc --version >/dev/null && make --version >/dev/null && vmchamp-info | grep features"); !strings.Contains(got, "build") {
		t.Errorf("vmchamp-info: %s", got)
	}
	if got := first.sh(t, "vmchamp-info | grep -E '^ *available'"); !strings.Contains(got, "f3tree (yours)") || !strings.Contains(got, "vmchamp setup") {
		t.Errorf("vmchamp-info, the user's feature available:\n%s", indent(got))
	}
	layer := first.layerKey(t)
	if b == "vm" {
		checkChain(t, first, layer)
	}

	second := newMachine(t, machineOpts{backend: b, distro: d, role: "fb"})
	second.setSetting(t, "features", "build")
	t0 = time.Now()
	out = second.start(t, startTimeout)
	secondTook := time.Since(t0)
	t.Logf("%s: first start with features=build %v, second (the cached layer) %v", b, firstTook.Round(100*time.Millisecond), secondTook.Round(100*time.Millisecond))
	if strings.Contains(out, "installed the features") {
		t.Errorf("the second start installed the features again:\n%s", indent(out))
	}
	if k := second.layerKey(t); k != layer {
		t.Errorf("the second machine is on layer %s, the first on %s", k, layer)
	}
	if got := second.sh(t, "gcc --version | head -n 1"); !strings.Contains(got, "gcc") {
		t.Errorf("no gcc from the layer: %s", got)
	}

	// Other features: another layer.
	third := newMachine(t, machineOpts{backend: b, distro: d, role: "fc"})
	third.setSetting(t, "features", "build,f3tree")
	out = third.start(t, buildTimeout)
	installedOrCached(t, third, out, "build f3tree")
	if k := third.layerKey(t); k == layer || k == "" {
		t.Errorf("other features on layer %q (the first's %s)", k, layer)
	}

	// The guard.
	bad := newMachine(t, machineOpts{backend: b, distro: d, role: "fx"})
	bad.setSetting(t, "features", "f3bad"+b)
	out, err := bad.run(t, buildTimeout, "start")
	if err == nil || !strings.Contains(out, plan.LayerHomeWrite) || !strings.Contains(out, "/root/.vmchamp-feature-was-here") {
		t.Errorf("a feature writing into /root: %v\n%s", err, indent(out))
	}

	// rm of the third: the first's and second's layer stays, so does
	// the base.
	if out, err := rmTerminal(third, 3*time.Minute, "rm", "--force"); err != nil {
		t.Fatalf("rm: %v\n%s", err, indent(out))
	}
	third.mu.Lock()
	third.removed = true
	third.mu.Unlock()
	if b == "vm" {
		if _, err := os.Stat(filepath.Join(live.cache, "vmchamp", "vm", "bases", engine.VMLayerName(layer), "root.qcow2")); err != nil {
			t.Errorf("the layer in use went with rm: %v", err)
		}
		// Reboot on the layer: still fine.
		first.must(t, 3*time.Minute, "stop")
		first.start(t, startTimeout)
		first.sh(t, "gcc --version >/dev/null")
	} else if out, err := engineCmd(b, 30*time.Second, "image", "inspect", plan.LayerImage(layer)); err != nil {
		t.Errorf("the layer image in use went: %v\n%s", err, out)
	}
}

var layerLabelRe = regexp.MustCompile(`"` + regexp.QuoteMeta(plan.LayerLabel) + `": "([0-9a-f]+)"`)

// layerKey is the features' layer the machine was made of (its label).
// installedOrCached: m's start (out) installed the features names, or
// took their layer from the cache a run before made (a kept cache: no
// "installed" line then), so m is on a layer either way.
func installedOrCached(t *testing.T, m *machine, out, names string) {
	t.Helper()
	if strings.Contains(out, "installed the features "+names) {
		return
	}
	if m.layerKey(t) == "" {
		t.Errorf("the start neither installed the features %s nor took a cached layer:\n%s", names, indent(out))
		return
	}
	t.Logf("features %s: the layer came from the cache", names)
}

func (m *machine) layerKey(t *testing.T) string {
	t.Helper()
	var text string
	if m.backend == "vm" {
		b, err := os.ReadFile(filepath.Join(m.vmDir(), "machine.json"))
		if err != nil {
			t.Fatal(err)
		}
		text = string(b)
	} else {
		out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{json .Config.Labels}}", m.vmName())
		if err != nil {
			t.Fatalf("inspect: %v\n%s", err, out)
		}
		text = strings.ReplaceAll(out, `":"`, `": "`)
	}
	sm := layerLabelRe.FindStringSubmatch(text)
	if sm == nil {
		t.Errorf("%s has no layer label:\n%s", m.name, indent(text))
		return ""
	}
	return sm[1]
}

// checkChain checks the vm machine's disk: a qcow2 overlay on the
// layer's, on the base's root.raw, and small.
func checkChain(t *testing.T, m *machine, layer string) {
	t.Helper()
	chain, err := engine.DiskChain(filepath.Join(m.vmDir(), "root.qcow2"))
	if err != nil || len(chain) != 3 {
		t.Fatalf("chain %+v: %v", chain, err)
	}
	if filepath.Base(filepath.Dir(chain[1].Path)) != engine.VMLayerName(layer) || chain[1].Format != "qcow2" || chain[2].Format != "raw" || filepath.Base(chain[2].Path) != "root.raw" {
		t.Errorf("chain %+v", chain)
	}
	for _, l := range chain {
		t.Logf("disk %s: %s, %d MiB of %d MiB", l.Path, l.Format, l.Allocated>>20, l.Size>>20)
	}
	if chain[0].Allocated > 512<<20 {
		t.Errorf("the machine's disk takes %d MiB", chain[0].Allocated>>20)
	}
}
