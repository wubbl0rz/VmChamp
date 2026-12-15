//go:build e2e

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

// TestBaseBuild builds fresh Debian vm bases from scratch, even with a kept
// cache (a TZ of its own makes a base nobody else has), one after the other
// so their times compare:
//
//   - host: on the host's Docker (DOCKER_HOST, no VMCHAMP_ENGINE); skipped
//     when DOCKER_HOST does not answer. The only test building on the host.
//   - builder: in the builder VM. Security audit VM-F6: each builder boot
//     gets a throwaway overlay on the read-only, summed image, so a file
//     root writes there during one build is gone in the next (self
//     rebuild). Also: self rebuild leaves the machine and status says a
//     newer base is ready, self repair without --yes refuses and keeps the
//     builder, start in a terminal asks and y remakes the machine.
//
// Each base must be built by this start, and the machine must work (ssh,
// /work mounted both ways).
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

// baseBuildStory starts a vm machine of d whose base is built via via with
// timezone tz and checks it; it returns the machine and the start's time
// (0 after a failure).
func baseBuildStory(t *testing.T, d *plan.Distro, via, tz string) (*machine, time.Duration) {
	role := map[string]string{engine.ViaHost: "bh", engine.ViaBuilder: "bb"}[via]
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: role, network: "internet"})
	if via == engine.ViaHost {
		// The host's Docker: as for a user who has it, no VMCHAMP_ENGINE.
		m.env = slices.DeleteFunc(m.env, func(kv string) bool { return kv == "VMCHAMP_ENGINE=vm" })
		m.env = append(m.env, "DOCKER_HOST="+cfg.dockerURL, "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
	}
	// On every command, so self rebuild rebuilds this base.
	m.env = append(m.env, "TZ="+tz)
	var bases []string
	t.Cleanup(func() {
		// Remove this test's bases if rm left them, so a kept cache still
		// builds anew next run; host images carry the kept-cache label
		// (runLabel), so remove those too. Runs before the machine's own
		// cleanup, while a rebuilt base is still known.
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

// selfRebuildVM checks that self rebuild uses a fresh builder overlay (no
// taint) and leaves m alone, that self repair without --yes keeps the
// builder, and that start then asks and y remakes m on the new base.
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
			r, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "vmchamp-builder", "*", "root.raw"))
			return r
		}
		before := builders()
		// It would ask to remove the builder: without a terminal it
		// refuses, naming --yes.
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

// builderImageSealed checks the builder image is read-only and has its sum.
func builderImageSealed(t *testing.T) {
	roots, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "vmchamp-builder", "*", "root.raw"))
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

// builderTaint runs vmchamp what (start or self rebuild debian) for m and,
// once the builder is up, cmd as root in it, which must print want (VM-F6).
// The overlay must be new to this run and gone after the builder stops.
// It returns vmchamp's output.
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
	// m was the builder's last user: it must stop and drop its overlay.
	waitUntil(t, 90*time.Second, "the builder to stop and its overlay to go", func() (bool, string) {
		left, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "vmchamp-builder", "root-*.qcow2*"))
		return !builderRunning() && len(left) == 0, fmt.Sprintf("running %t, overlays %q", builderRunning(), left)
	})
	return r.out
}

// builderOverlays are the overlays the builder booted on in this run.
var builderOverlays []string
