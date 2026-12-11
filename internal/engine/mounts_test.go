package engine

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The setting mounts: ro ones are read-only virtiofs shares (virtiofsd
// --readonly), mounted after /work and the home; a resize replaces them
// and keeps /work and the home.
func TestVMExtraMounts(t *testing.T) {
	o := testUp()
	o.Mounts = []string{"/h/u/df:/home/max/df:ro", "/h/u/ai:/home/max/ai"}
	s, err := newVMState(o)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := vmSpecOf(s, "/m", "/r", "k", "r", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []VMShare{{Tag: "vol0", Dir: "/src/web", Pin: true}, {Tag: "vol1", Dir: "/h/web", Pin: true},
		{Tag: "vol2", Dir: "/h/u/df", Pin: true, ReadOnly: true}, {Tag: "vol3", Dir: "/h/u/ai", Pin: true}}
	if !reflect.DeepEqual(spec.Shares, want) {
		t.Errorf("shares %+v", spec.Shares)
	}
	if !strings.Contains(spec.Cmdline, plan.CmdlineMounts+"=vol0:/work,vol1:/home/max,vol2:/home/max/df,vol3:/home/max/ai ") {
		t.Errorf("cmdline %s", spec.Cmdline)
	}
	if a := virtiofsdArgs(spec.Shares[2], "/s"); !slices.Contains(a, "--readonly") {
		t.Errorf("virtiofsd of a ro mount: %q", a)
	}
	if a := virtiofsdConfineArgs(spec.Shares[2], "/v"); !slices.Contains(a, "--readonly") {
		t.Errorf("confined virtiofsd of a ro mount: %q", a)
	}
	if p := VirtiofsdConfine(spec.Shares[2]); len(p.RW) != 0 {
		t.Errorf("confine of a ro mount writes: %+v", p)
	}

	dir := t.TempDir()
	if err := createQcow2(filepath.Join(dir, vmOverlayFile), "", "", 30<<30); err != nil {
		t.Fatal(err)
	}
	vols := []string{"/srv/x:/vmchamp/host/srv/x:ro"}
	if err := resizeVMState(dir, s, Sizes{Mounts: &vols}, map[string]string{SettingLabel("mounts"): vols[0]}); err != nil {
		t.Fatal(err)
	}
	back, _ := loadVMState(dir)
	wantM := []vmMount{{Host: "/src/web", Guest: "/work"}, {Host: "/h/web", Guest: "/home/max"},
		{Host: "/srv/x", Guest: "/vmchamp/host/srv/x", ReadOnly: true, Extra: true}}
	if !reflect.DeepEqual(back.Mounts, wantM) || back.Labels[SettingLabel("mounts")] != vols[0] {
		t.Errorf("resized mounts %+v", back.Mounts)
	}
	none := []string{}
	if err := resizeVMState(dir, back, Sizes{Mounts: &none}, nil); err != nil {
		t.Fatal(err)
	}
	if back, _ = loadVMState(dir); len(back.Mounts) != 2 {
		t.Errorf("no mounts left: %+v", back.Mounts)
	}
}

// A container's binds: the project's volumes and the mounts, ro ones
// with :ro (Podman: with nosuid,nodev after it).
func TestDockerExtraMounts(t *testing.T) {
	o := UpOptions{Name: "n", Image: "i", Network: NetInternet, Volumes: []string{"/p:/work"}, Mounts: []string{"/h/df:/home/u/df:ro", "/h/ai:/home/u/ai"}}
	c, err := dockerConfig(o, engineKind{seccomp: "{}", boot: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/p:/work", "/h/df:/home/u/df:ro", "/h/ai:/home/u/ai"}; !slices.Equal(c.HostConfig.Binds, want) {
		t.Errorf("docker binds %q", c.HostConfig.Binds)
	}
	c, err = dockerConfig(o, engineKind{podman: true, rootless: true, seccomp: "/p.json", boot: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/p:/work:nosuid,nodev", "/h/df:/home/u/df:ro,nosuid,nodev", "/h/ai:/home/u/ai:nosuid,nodev"}; !slices.Equal(c.HostConfig.Binds, want) {
		t.Errorf("podman binds %q", c.HostConfig.Binds)
	}
}
