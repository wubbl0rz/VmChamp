//go:build vmlive

package e2e

import (
	"fmt"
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
// its layer; rm leaves a layer machines are on. Podman (the same
// engine code as Docker's) only in the weekly run. The backends one
// after the other: each holds up to four machines at once.
func TestFeatures(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b == "podman" && !cfg.weekly {
				t.Skipf("podman: in the weekly run (%s=weekly)", envMode)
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

// pkgInstall is a shell command that installs pkg with the machine's
// package manager, as the user with sudo.
func pkgInstall(pkg string) string {
	return `if command -v apt-get >/dev/null; then sudo apt-get update -q && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q ` + pkg +
		`; elif command -v dnf >/dev/null; then sudo dnf install -y -q ` + pkg +
		`; else sudo pacman -Syu --needed --noconfirm ` + pkg + `; fi`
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
	if f := m.filterJSON(t); len(f.Rules) != 0 {
		t.Errorf("unattended filter: rules %q after add and rm", f.ruleTexts())
	}
	// No rules: a hint, and the command that adds mise's suggestion
	// (the wording: cmd/vmchamp/filter_test.go).
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !hasTag(out, "hint") || !hasWords(out, "mise", "vmchamp filter add", "allow name/https @mise:@https") {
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
	first.sh(t, "gcc --version >/dev/null && make --version >/dev/null")
	if in := first.infoJSON(t); !slices.Contains(in.Features, "build") || !slices.Contains(in.Available, "f3tree") || !slices.Contains(in.Own, "f3tree") {
		t.Errorf("vmchamp-info --json: features %q, available %q, own %q; want build installed, f3tree available and the user's", in.Features, in.Available, in.Own)
	}
	layer := first.layerKey(t)
	if b == "vm" {
		checkChain(t, first, layer)
	}

	second := newMachine(t, machineOpts{backend: b, distro: d, role: "fb"})
	second.setSetting(t, "features", "build")
	stamp := layerStamp(t, b, layer)
	t0 = time.Now()
	out = second.start(t, startTimeout)
	secondTook := time.Since(t0)
	t.Logf("%s: first start with features=build %v, second (the cached layer) %v", b, firstTook.Round(100*time.Millisecond), secondTook.Round(100*time.Millisecond))
	if now := layerStamp(t, b, layer); now != stamp {
		t.Errorf("the second start made the layer anew (%s → %s), not the cached one:\n%s", stamp, now, indent(out))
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
	// Refused with the guard's marker (plan.LayerHomeWrite, which the
	// layer script prints and the engine looks for) and the path.
	// --yes: an old base's question (a kept cache) does not come first.
	out, err := bad.run(t, buildTimeout, "start", "--detach", "--yes")
	if !wantRefused(t, "a feature writing into /root", out, err, "/root/.vmchamp-feature-was-here") || !strings.Contains(out, plan.LayerHomeWrite) {
		t.Errorf("a feature writing into /root: no guard marker %q:\n%s", plan.LayerHomeWrite, indent(out))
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
// took their layer from the cache a run before made (a kept cache), so
// m is on a layer either way.
func installedOrCached(t *testing.T, m *machine, out, names string) {
	t.Helper()
	if m.layerKey(t) == "" {
		t.Errorf("the start of features %s left the machine on no layer:\n%s", names, indent(out))
	}
}

// layerStamp tells one making of the features' layer from another: a
// vm's layer disk (its mtime and size), a container's layer image (its
// ID).
func layerStamp(t *testing.T, b, layer string) string {
	t.Helper()
	if b == "vm" {
		fi, err := os.Stat(filepath.Join(live.cache, "vmchamp", "vm", "bases", engine.VMLayerName(layer), "root.qcow2"))
		if err != nil {
			t.Fatalf("the layer's disk: %v", err)
		}
		return fmt.Sprintf("%s %d", fi.ModTime().Format(time.RFC3339Nano), fi.Size())
	}
	id, err := engineCmd(b, 30*time.Second, "image", "inspect", "--format", "{{.Id}}", plan.LayerImage(layer))
	if err != nil {
		t.Fatalf("the layer image: %v\n%s", err, id)
	}
	return strings.TrimSpace(id)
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
