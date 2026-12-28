package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// nixEngine is a fake Docker of ID id with volumes; labels are those they
// were made with.
func nixEngine(t *testing.T, id string) (cli *docker.Client, ep Endpoint, volumes map[string]map[string]string) {
	t.Helper()
	volumes = map[string]map[string]string{}
	host := serveEngine(t, "", func(w http.ResponseWriter, r *http.Request) {
		_, name, isVol := strings.Cut(r.URL.Path, "/volumes/")
		switch {
		case engineMeta(w, r, dockerVersion, fmt.Sprintf(`{"ID":%q,"Name":%q}`, id, thisHostName())):
		case isVol && name == "create":
			var v struct {
				Name   string
				Labels map[string]string
			}
			json.NewDecoder(r.Body).Decode(&v)
			volumes[v.Name] = v.Labels
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"Name":%q}`, v.Name)
		case isVol && volumes[name] == nil:
			http.Error(w, "no such volume", http.StatusNotFound)
		case isVol && r.Method == http.MethodDelete:
			delete(volumes, name)
			w.WriteHeader(http.StatusNoContent)
		case isVol:
			fmt.Fprintf(w, `{"Name":%q}`, name)
		default:
			http.NotFound(w, r)
		}
	})
	cli, err := docker.NewClient(host)
	if err != nil {
		t.Fatal(err)
	}
	return cli, Endpoint{Host: host}, volumes
}

// On a Mac the store of a container's home is a volume, the same one for
// each new container; a lost one and another engine's are made anew and
// said; it goes with the home. On Linux the share stays.
func TestNixVolumes(t *testing.T) {
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "web-1234abcd")
	in := []string{"/src:/work", home + ":/home/max", home + "/.nix:/nix"}
	cli, ep, volumes := nixEngine(t, "one")
	var log strings.Builder

	onNixDisk(t, false)
	if out, name, err := nixVolumes(ctx, cli, ep, &log, in); err != nil || name != "" || !slices.Equal(out, in) || len(volumes) != 0 {
		t.Errorf("Linux: %q %q %v, volumes %v", out, name, err, volumes)
	}

	onNixDisk(t, true)
	out, name, err := nixVolumes(ctx, cli, ep, &log, in)
	if err != nil || !strings.HasPrefix(name, nixVolumePrefix) || !slices.Equal(out, []string{in[0], in[1], name + ":/nix"}) {
		t.Fatalf("%q %q %v", out, name, err)
	}
	if in[2] != home+"/.nix:/nix" {
		t.Error("the caller's volumes changed")
	}
	if volumes[name][NixVolumeLabel] != "true" {
		t.Errorf("labels %v", volumes[name])
	}
	if _, again, err := nixVolumes(ctx, cli, ep, &log, in); err != nil || again != name || log.String() != "" {
		t.Errorf("a new container: %q %v, said %q", again, err, log.String())
	}

	delete(volumes, name)
	_, second, err := nixVolumes(ctx, cli, ep, &log, in)
	if err != nil || second == name || volumes[second] == nil || !strings.Contains(log.String(), "gone from the engine") {
		t.Errorf("after a prune: %q %v, said %q", second, err, log.String())
	}

	log.Reset()
	cli2, ep2, volumes2 := nixEngine(t, "two")
	_, third, err := nixVolumes(ctx, cli2, ep2, &log, in)
	if err != nil || volumes2[third] == nil || len(volumes) != 0 || !strings.Contains(log.String(), "another engine") {
		t.Errorf("another engine: %q %v, left on the old one %v, said %q", third, err, volumes, log.String())
	}

	if err := RemoveNixVolume(ctx, home); err != nil || len(volumes2) != 0 {
		t.Errorf("removed: %v, left %v", err, volumes2)
	}
	if _, err := os.Lstat(home + project.NixVolumeExt); !os.IsNotExist(err) {
		t.Errorf("the note: %v", err)
	}
	if err := RemoveNixVolume(ctx, home); err != nil {
		t.Errorf("without a note: %v", err)
	}
	// A note that names a volume not ours is not acted on.
	if err := os.WriteFile(home+project.NixVolumeExt, []byte(`{"volume":"data","host":"`+ep2.Host+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	volumes2["data"] = map[string]string{}
	if err := RemoveNixVolume(ctx, home); err == nil || volumes2["data"] == nil {
		t.Errorf("another's volume: %v", err)
	}
}

func TestNixVolumeMissing(t *testing.T) {
	m := &Machine{Backend: BackendContainer, Labels: map[string]string{SettingLabel("features"): "nix"}}
	onNixDisk(t, false)
	if NixVolumeMissing(m) || NixOnDisk(m) {
		t.Error("Linux")
	}
	onNixDisk(t, true)
	if !NixVolumeMissing(m) || NixOnDisk(m) {
		t.Error("an old container")
	}
	m.Labels[NixVolumeLabel] = "vmchamp-nix-1"
	if NixVolumeMissing(m) || !NixOnDisk(m) {
		t.Error("one with the volume")
	}
	delete(m.Labels, NixVolumeLabel)
	m.Labels[SettingLabel("features")] = "mise"
	if NixVolumeMissing(m) {
		t.Error("without the feature")
	}
	m.Labels[SettingLabel("features")], m.Backend = "nix", BackendVM
	if NixVolumeMissing(m) {
		t.Error("a vm")
	}
}
