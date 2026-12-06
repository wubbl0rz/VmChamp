package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// The mounts vmchamp-info shows: /work (project dir, or the clone in
// the home dir; none for a scratch machine) and the home, by their
// paths in the machine only: the host's would name the host user and
// their dirs (VV-5).
func TestHostMounts(t *testing.T) {
	for dir, want := range map[string]string{"/home/max/repos/app": "/work /home/dev", "/srv/app": "/work /home/dev", "": "/home/dev"} {
		p := &project.Project{Name: "app", User: "dev", Dir: dir}
		var got []string
		for _, m := range hostMounts(p) {
			got = append(got, m.Guest)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %q, want %q", dir, got, want)
		}
	}
	// Nothing of the host's paths in what Setup records.
	p := &project.Project{Name: "app", User: "dev", Dir: "/home/max/repos/app"}
	if s := plan.Setup(plan.Machine{User: "dev", Name: "app", Mounts: hostMounts(p)}); strings.Contains(s, "/home/max") || strings.Contains(s, "repos") {
		t.Errorf("Setup has host paths:\n%s", s)
	}
	for in, want := range map[[2]string]string{
		{"/home/max", "/home/max"}: "~", {"/home/maxi/x", "/home/max"}: "/home/maxi/x", {"/x", ""}: "/x", {"/x", "/"}: "/x",
	} {
		if got := tildeHome(in[0], in[1]); got != want {
			t.Errorf("tildeHome%q: got %q, want %q", in, got, want)
		}
	}
}

// What setupOf gives vmchamp-info: the name, the backend, the mode, and
// the host alias of the machine's own network, only where netd runs it
// in mode all.
func TestSetupOfInfo(t *testing.T) {
	p := &project.Project{Name: "my_app", User: "dev"}
	net3, err := netd.ParseNetwork("10.0.3.0/24")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		backend, network string
		net              netd.Network
		wantBackend      string
		wantAlias        string
	}{
		{engine.BackendVM, engine.NetAll, net3, plan.InfoBackendVM, "10.0.3.254"},
		{engine.BackendVM, engine.NetAll, netd.Default, plan.InfoBackendVM, "10.0.2.254"},
		// Its network unknown: no alias rather than a wrong one.
		{engine.BackendVM, engine.NetAll, netd.Network{}, plan.InfoBackendVM, ""},
		{engine.BackendVM, engine.NetInternet, net3, plan.InfoBackendVM, ""},
		{engine.BackendDocker, engine.NetAll, net3, plan.InfoBackendContainer, "10.0.3.254"},
		{engine.BackendDocker, engine.NetFiltered, net3, plan.InfoBackendContainer, "10.0.3.254"},
		{engine.BackendDocker, engine.NetAll, netd.Network{}, plan.InfoBackendContainer, ""},
	} {
		m := &engine.Machine{Backend: c.backend, Net: c.net, Labels: map[string]string{engine.SettingLabel("network"): c.network}}
		got := setupOf(p, &settings.Settings{}, m, "key", nil)
		if got.Name != "my_app" || got.Backend != c.wantBackend || got.Network != c.network || got.HostAlias != c.wantAlias {
			t.Errorf("%s %s %v: %+v", c.backend, c.network, c.net, got)
		}
	}
	// The Linux by its settings name (the default without one), for
	// vmchamp-info's features available.
	m := &engine.Machine{Backend: engine.BackendDocker, Labels: map[string]string{}}
	if got := setupOf(p, &settings.Settings{Distro: "alma9"}, m, "key", nil); got.Linux != "alma9" {
		t.Errorf("linux %q", got.Linux)
	}
	if got := setupOf(p, &settings.Settings{}, m, "key", nil); got.Linux != plan.Distros[0].Name {
		t.Errorf("default linux %q", got.Linux)
	}
}
