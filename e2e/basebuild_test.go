//go:build vmlive

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestBaseBuild is the run's fresh vm bases, Debian, each from scratch
// also with a kept cache (a timezone of its own, TZ: a base nobody else
// has; rm takes it, the cleanup too), one after the other (their times
// compare):
//
//   - host: built on the host's Docker (DOCKER_HOST, no VMCHAMP_ENGINE;
//     the base's record says engine.ViaHost). Skipped when the run's
//     DOCKER_HOST does not answer.
//   - builder: built in the builder VM (VMCHAMP_ENGINE=vm, the
//     harness's default for vm; engine.ViaBuilder). Security audit
//     VM-F6: each boot of the builder runs on a throwaway overlay of its
//     own on the fixed image: during the build root in the builder
//     writes a file into its root; the builder stops after it and its
//     overlay is gone. Then self rebuild builds the base anew, which
//     boots the builder again, on another overlay, where the file is
//     not there; self rebuild leaves the machine, status says a newer
//     base is ready, self repair without --yes and a terminal checks the
//     vm tools (in use: only checked) and keeps the builder; start in a
//     terminal asks and y makes the machine anew of the new disk. The
//     builder image's root.raw is read-only and has its root.sum.
//
// Each start's record has a build time after the start began. The
// machine works: ssh runs echo, /work is the project dir, mounted, both
// ways. Each logs its build time (the start up to "ready").
//
// TestVM checks that the bases of its distros came from the builder;
// this is the one place that builds on the host's engine.
func TestBaseBuild(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	d := plan.Debian
	took := map[string]time.Duration{}
	t.Run("host", func(t *testing.T) {
		if why := engineReady("docker"); why != "" {
			t.Skip(why)
		}
		m, dur := baseBuildStory(t, d, engine.ViaHost, "Etc/GMT+3")
		if dur > 0 {
			took["host"] = dur
			rmAndCheck(t, m)
		}
	})
	t.Run("builder", func(t *testing.T) {
		m, dur := baseBuildStory(t, d, engine.ViaBuilder, "Etc/GMT+9")
		if dur == 0 {
			return
		}
		took["builder"] = dur
		selfRebuildVM(t, m)
		rmAndCheck(t, m)
		builderImageSealed(t)
	})
	if h, b := took["host"], took["builder"]; h > 0 && b > 0 {
		t.Logf("fresh Debian vm base to ready: host's Docker %v, builder VM %v", h, b)
	}
}

// baseBuildStory makes a vm machine of d whose base is built via via
// (engine.ViaHost or engine.ViaBuilder; the builder's with the taint
// written in it) with timezone tz and checks it; it returns the machine
// and the start's time (0 after a failure).
func baseBuildStory(t *testing.T, d *plan.Distro, via, tz string) (*machine, time.Duration) {
	role := map[string]string{engine.ViaHost: "bh", engine.ViaBuilder: "bb"}[via]
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: role, network: "internet"})
	if via == engine.ViaHost {
		// The host's Docker: as for a user who has it, no VMCHAMP_ENGINE.
		m.env = slices.DeleteFunc(m.env, func(kv string) bool { return kv == "VMCHAMP_ENGINE=vm" })
		m.env = append(m.env, "DOCKER_HOST="+cfg.dockerURL, "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
	}
	// Every command of the machine: self rebuild rebuilds this base.
	m.env = append(m.env, "TZ="+tz)
	var bases []string
	t.Cleanup(func() {
		// Only this test's bases (its timezone), if rm left them: the
		// next run, also with a kept cache, builds them again. An image
		// on the host's Docker carries a kept cache's label, which keeps
		// it across runs (runLabel): it goes too. (Before the machine's
		// own cleanup: its base now, a rebuilt one, is still known.)
		if b := baseOf(m); b != "" && !slices.Contains(bases, b) {
			bases = append(bases, b)
		}
		for _, base := range bases {
			if b, ok := baseRecord(base); ok && via == engine.ViaHost && b.ID != "" {
				engineCmd("docker", time.Minute, "rmi", "-f", b.ID)
			}
			if base != "" {
				os.RemoveAll(filepath.Join(live.cache, "vmchamp", "vm", "bases", base))
			}
		}
	})

	t0 := time.Now()
	var out string
	if via == engine.ViaBuilder {
		out = builderTaint(t, m, "start", "echo vmchamp-e2e > "+builderTaintFile+" && sync && echo written", "written")
	} else {
		out = m.start(t, buildTimeout)
	}
	took := time.Since(t0).Round(time.Second)
	base := baseOf(m)
	bases = append(bases, base)
	b, ok := baseRecord(base)
	switch {
	case !ok:
		t.Fatalf("no record of the base disk %.12s in the bases file:\n%s", base, indent(out))
	case b.Via != via:
		t.Fatalf("the base was built via %q, want %q:\n%s", b.Via, via, indent(out))
	}
	if at, err := time.Parse(time.RFC3339, b.Built); err != nil || at.Before(t0.Truncate(time.Second)) {
		t.Fatalf("the base was not built by this start (built %q, the start began %s):\n%s",
			b.Built, t0.UTC().Format(time.RFC3339), indent(out))
	}
	t.Logf("%s: fresh %s vm base via %s (TZ=%s), start to ready in %v", m.name, d.Name, via, tz, took)

	// The machine works: ssh, and /work is the project, mounted.
	if got := strings.TrimSpace(m.sh(t, "echo vmchamp-e2e-ssh")); got != "vmchamp-e2e-ssh" {
		t.Errorf("ssh echo: %q", got)
	}
	if fs := strings.TrimSpace(m.sh(t, "findmnt -n -o FSTYPE /work")); fs != "virtiofs" {
		t.Errorf("/work: file system %q, want virtiofs (mounted)", fs)
	}
	if err := os.WriteFile(filepath.Join(m.dir, "from-host"), []byte("host "+m.name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(m.sh(t, "cat /work/from-host && echo machine > /work/from-machine")); got != "host "+m.name {
		t.Errorf("/work/from-host in the machine: %q", got)
	}
	if got, err := os.ReadFile(filepath.Join(m.dir, "from-machine")); err != nil || strings.TrimSpace(string(got)) != "machine" {
		t.Errorf("from-machine on the host: %q %v", got, err)
	}
	if t.Failed() {
		return m, 0
	}
	return m, took
}

// selfRebuildVM: on m (running, its base built in the builder with the
// taint), self rebuild debian builds the base anew in the builder,
// another boot of it, where the taint is not there; it leaves the
// machine, status says a newer base is ready; self repair (no --yes, no
// terminal) checks the vm tools and keeps the builder; stopped, start
// in a terminal asks and y makes the machine anew of the new disk.
func selfRebuildVM(t *testing.T, m *machine) {
	disk := func() string {
		b, _ := os.ReadFile(filepath.Join(m.vmDir(), "machine.json"))
		return string(b)
	}
	before := disk()
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("self rebuild", func(t *testing.T) {
		builderTaint(t, m, "self rebuild", "if test -e "+builderTaintFile+"; then echo tainted; else echo clean; fi", "clean")
		if disk() != before {
			t.Error("self rebuild changed the machine")
		}
		if st := m.statusJSON(t); !st.NewerBase {
			t.Errorf("unattended status after self rebuild: no newer_base")
		}
	}) {
		return
	}
	st.check("repair checks", func(t *testing.T) {
		builders := func() []string {
			r, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "builder", "*", "root.raw"))
			return r
		}
		before := builders()
		// It would ask to remove the builder: without a terminal it
		// refuses, naming --yes, after its parts (by their labels).
		out, err := m.run(t, cmdTimeout, "self", "repair")
		wantRefused(t, "self repair without --yes", out, err, "vm tools", "builder vm", "--yes")
		if after := builders(); len(before) == 0 || !slices.Equal(after, before) {
			t.Errorf("repair (no --yes, no terminal) changed the builder: %q → %q", before, after)
		}
	})
	if !st.step("stop", func(t *testing.T) { m.must(t, cmdTimeout, "stop") }) {
		return
	}
	st.check("y rebuilds", func(t *testing.T) {
		tm := m.startTerm(t, buildTimeout, "start")
		tm.expect(t, startTimeout, `(?i)newer base`)
		tm.send("y\r")
		tm.expect(t, buildTimeout, readyRe(m.name))
		tm.cancel()
		tm.wait(10 * time.Second)
		if disk() == before {
			t.Error("y kept the machine")
		}
		if st := m.statusJSON(t); st.NewerBase {
			t.Errorf("unattended status after y: newer_base")
		}
	})
}

// builderImageSealed: the builder's image, read-only, as its bootstrap
// sealed it, with its sum.
func builderImageSealed(t *testing.T) {
	roots, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "builder", "*", "root.raw"))
	if len(roots) == 0 {
		t.Fatal("no builder image")
	}
	for _, r := range roots {
		fi, err := os.Stat(r)
		if err != nil || fi.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s: %v %v, want read-only", r, fi.Mode(), err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(r), "root.sum")); err != nil {
			t.Errorf("%s: no sum: %v", r, err)
		}
	}
}

// builderTaint runs vmchamp what (start, or self rebuild debian) for m,
// which builds a base in the builder, and meanwhile, once the builder is
// ready, cmd as root in it, which must say want (VM-F6: the first
// writes the taint, a later one finds it gone). The builder's overlay
// must be one no boot before had; after the command the builder stops
// (m let go of it, the last user) and its overlay is gone. It returns
// the command's output.
func builderTaint(t *testing.T, m *machine, what, cmd, want string) string {
	t.Helper()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		var out string
		var err error
		if what == "start" {
			out, err = m.run(t, buildTimeout, "start", "--detach", "--yes")
		} else {
			out, err = m.run(t, buildTimeout, "self", "rebuild", "debian")
		}
		done <- result{out, err}
	}()
	var said, overlay string
	var r result
wait:
	for {
		select {
		case r = <-done:
			break wait
		case <-time.After(500 * time.Millisecond):
		}
		if said != "" || !builderReady() {
			continue
		}
		overlay = builderOverlay(t)
		out, err := builderRoot(t, cmd)
		if err != nil {
			t.Errorf("%s: in the builder: %v\n%s", what, err, out)
			said = "-"
			continue
		}
		said = strings.TrimSpace(out)
		t.Logf("%s: the builder's root on %s: %s", what, filepath.Base(overlay), said)
	}
	if r.err != nil {
		t.Fatalf("%s: %v\n%s", what, r.err, indent(r.out))
	}
	if what == "start" {
		m.wantRunning(t, what, r.out)
	}
	switch {
	case said == "":
		t.Fatalf("%s: the builder never was ready while it ran (no build?):\n%s", what, indent(r.out))
	case said != want:
		t.Errorf("%s: in the builder %q, want %q (%s from a build before?)", what, said, want, builderTaintFile)
	}
	if overlay == "" || slices.Contains(builderOverlays, overlay) {
		t.Errorf("%s: the builder's overlay %q (before: %q)", what, overlay, builderOverlays)
	}
	builderOverlays = append(builderOverlays, overlay)
	// The command let go of the builder, the last user: it stopped, and
	// its overlay went with it.
	waitUntil(t, 90*time.Second, "the builder to stop and its overlay to go", func() (bool, string) {
		left, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "builder", "root-*.qcow2*"))
		return !builderRunning() && len(left) == 0, fmt.Sprintf("running %t, overlays %q", builderRunning(), left)
	})
	return r.out
}

// builderOverlays are the overlays the builder booted on in this run
// (builderTaint).
var builderOverlays []string
