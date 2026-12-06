//go:build vmlive

package e2e

import (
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

// TestBaseBuild: the two ways a vm base is built, each from scratch,
// Debian, one after the other (their times compare):
//
//   - host: on the host's Docker (DOCKER_HOST, no VMCHAMP_ENGINE; the
//     base's record says engine.ViaHost). Skipped when the run's
//     DOCKER_HOST does not answer.
//   - builder: in the builder VM (VMCHAMP_ENGINE=vm, the harness's
//     default for vm; engine.ViaBuilder).
//
// Each start runs with a timezone of its own (TZ), so the base is one
// nobody else has and is built anew; the record's build time is after
// the start began. Then the machine works: ssh runs echo, /work is the
// project dir, mounted, both ways. Each logs its build time (the start
// up to "ready"). rm at the end, which takes the base with it.
//
// The builder path is also in every TestVM story (builtBase) and in
// TestBuilderFresh (the builder's overlay); this is the one place that
// builds on the host's engine, and the pair's times side by side.
func TestBaseBuild(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	d := plan.DistroByName("debian")
	if d == nil {
		t.Fatal("no distro debian")
	}
	took := map[string]time.Duration{}
	for _, path := range []struct {
		name, via, tz string
	}{
		{"host", engine.ViaHost, "Etc/GMT+3"},
		{"builder", engine.ViaBuilder, "Etc/GMT+9"},
	} {
		t.Run(path.name, func(t *testing.T) {
			if path.via == engine.ViaHost {
				if why := engineReady("docker"); why != "" {
					t.Skip(why)
				}
			}
			if dur := baseBuildStory(t, d, path.via, path.tz); dur > 0 {
				took[path.name] = dur
			}
		})
	}
	if h, b := took["host"], took["builder"]; h > 0 && b > 0 {
		t.Logf("fresh Debian vm base to ready: host's Docker %v, builder VM %v", h, b)
	}
}

// baseBuildStory makes a vm machine of d whose base is built via via
// (engine.ViaHost or engine.ViaBuilder) with timezone tz, checks the
// machine and removes it; it returns the start's time.
func baseBuildStory(t *testing.T, d *plan.Distro, via, tz string) time.Duration {
	role := map[string]string{engine.ViaHost: "bh", engine.ViaBuilder: "bb"}[via]
	m := newMachine(t, machineOpts{backend: "vm", distro: d, role: role, network: "internet"})
	if via == engine.ViaHost {
		// The host's Docker: as for a user who has it, no VMCHAMP_ENGINE.
		m.env = slices.DeleteFunc(m.env, func(kv string) bool { return kv == "VMCHAMP_ENGINE=vm" })
		m.env = append(m.env, "DOCKER_HOST="+cfg.dockerURL, "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
	}
	m.env = append(m.env, "TZ="+tz)
	var base string
	t.Cleanup(func() {
		// Only this test's base (its timezone): the next run, also with
		// a kept cache, builds it again.
		if base != "" {
			os.RemoveAll(filepath.Join(live.cache, "vmchamp", "vm", "bases", base))
		}
	})

	t0 := time.Now()
	out := m.start(t, buildTimeout)
	took := time.Since(t0).Round(time.Second)
	base = baseOf(m)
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
	if !strings.Contains(out, "making the disk") {
		t.Errorf("the start made no disk:\n%s", indent(out))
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
	rmAndCheck(t, m)
	return took
}
