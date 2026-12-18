package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

func TestProjectNone(t *testing.T) {
	sec := Project(&Env{Ctx: context.Background()})
	if len(sec.Items) != 1 || sec.Items[0].Status != Info || sec.Items[0].Brief != "none here" {
		t.Errorf("%+v", sec)
	}
}

func TestSettingsItem(t *testing.T) {
	fakeXDG(t)
	p := &project.Project{Name: "app", Dir: "/src/app", User: "dev"}
	if s, it := settingsItem(p); s != nil || it.Status != Info || it.Brief != "" {
		t.Errorf("missing: %+v", it)
	}
	path, _ := p.SettingsFile()
	writeSized(t, path, 0)
	os.WriteFile(path, []byte("cpus = \"x\"\n"), 0o644)
	if s, it := settingsItem(p); s != nil || it.Status != Fail || !strings.Contains(it.Hint, "vmchamp setup") || strings.Contains(it.Detail, "\n") {
		t.Errorf("broken: %+v", it)
	}
	good := &settings.Settings{Backend: engine.BackendContainer}
	os.WriteFile(path, good.Format(p.Dir), 0o644)
	s, it := settingsItem(p)
	if s == nil || it.Status != OK {
		t.Errorf("good: %+v", it)
	}
}

// networkItem: a vm project whose network start refuses here fails;
// any other has no item.
func TestNetworkItem(t *testing.T) {
	defer engine.SwapQEMU()() // its vsock needs a tool
	noVsock := func(b, n string) error {
		if b == engine.BackendVM && engine.IsolatedNetwork(n) {
			return errors.New("network " + n + " needs vhost-device-vsock: see vmchamp self status")
		}
		return nil
	}
	vm := &settings.Settings{Backend: engine.BackendVM, Network: engine.NetClosed}
	it, ok := networkItem(vm, noVsock)
	if !ok || it.Status != Fail || it.Detail != "closed needs vhost-device-vsock, missing here: start refuses" || it.Hint == "" {
		t.Errorf("closed without vsock: %+v %v", it, ok)
	}
	for _, s := range []*settings.Settings{
		nil,
		{Backend: engine.BackendVM, Network: engine.NetInternet},
		{Backend: engine.BackendVM, Network: engine.NetFiltered},
		{Backend: engine.BackendContainer, Network: engine.NetFiltered},
	} {
		if it, ok := networkItem(s, noVsock); ok {
			t.Errorf("%+v: %+v", s, it)
		}
	}
	if _, ok := networkItem(vm, func(string, string) error { return nil }); ok {
		t.Error("with vsock")
	}
}

func TestProjectReadOnly(t *testing.T) {
	h := fakeXDG(t)
	dir := filepath.Join(h, "src", "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := project.Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := treePaths(t, h)
	sec := Project(&Env{Ctx: context.Background(), Home: h, Project: p})
	if after := treePaths(t, h); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("Project changed the tree:\nbefore %q\nafter  %q", before, after)
	}
	// No Briefs either: status shows the project above the checks.
	for _, it := range sec.Items {
		if it.Status != Info && it.Status != OK || it.Brief != "" {
			t.Errorf("problem or brief: %+v", it)
		}
	}
}
