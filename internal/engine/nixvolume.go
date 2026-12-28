package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The Nix store of a container machine on a Mac (nixdisk.go): a named
// volume of its engine. Which one is noted beside the home, so it follows
// the home whatever the project or its machine is called: kept for a new
// machine, moved and removed with the home.

// NixVolumeLabel is on the volume ("true") and on the container that has it
// (the volume's name). A container with the feature nix and without it was
// made before: NixVolumeMissing.
const NixVolumeLabel = "vmchamp.nix"

// nixVolumePrefix starts the volumes' names.
const nixVolumePrefix = "vmchamp-nix-"

// nixVolume is the note <home>.nix.volume.
type nixVolume struct {
	Volume   string `json:"volume"`
	EngineID string `json:"engine_id"`
	Host     string `json:"host"` // the engine's, to remove the volume
}

// NixVolumeMissing tells whether the container machine m has its Nix store
// on a share that cannot hold one: it needs a new container.
func NixVolumeMissing(m *Machine) bool {
	return nixOnDisk && m.Backend == BackendContainer && hasFeature(m.Labels, "nix") && m.Labels[NixVolumeLabel] == ""
}

func readNixVolume(home string) (*nixVolume, error) {
	b, err := os.ReadFile(home + project.NixVolumeExt)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v nixVolume
	if err := json.Unmarshal(b, &v); err != nil || !strings.HasPrefix(v.Volume, nixVolumePrefix) {
		return nil, fmt.Errorf("%s: no note of a Nix store", home+project.NixVolumeExt)
	}
	return &v, nil
}

// nixVolumes is vols with the store of a home on its volume instead of the
// share, made when it is not there, and the volume's name ("" for none).
func nixVolumes(ctx context.Context, cli *docker.Client, ep Endpoint, log io.Writer, vols []string) ([]string, string, error) {
	for i, v := range vols {
		host, guest, _ := strings.Cut(v, ":")
		home := nixHome(host, guest)
		if home == "" {
			continue
		}
		name, err := ensureNixVolume(ctx, cli, ep, log, home)
		if err != nil {
			return nil, "", fmt.Errorf("the volume of the Nix store: %w", err)
		}
		vols = slices.Clone(vols)
		vols[i] = name + ":/nix"
		return vols, name, nil
	}
	return vols, "", nil
}

func ensureNixVolume(ctx context.Context, cli *docker.Client, ep Endpoint, log io.Writer, home string) (string, error) {
	id, err := EngineID(cli)
	if err != nil {
		return "", err
	}
	old, err := readNixVolume(home)
	if err != nil {
		return "", err
	}
	if old != nil && old.EngineID == id {
		_, err := cli.InspectVolume(old.Volume)
		if err == nil {
			return old.Volume, nil
		}
		if !errors.Is(err, docker.ErrNoSuchVolume) {
			return "", err
		}
		ui.WarnTo(log, "the Nix store is gone from the engine (volume %s): a new one is set up · devbox global install in the machine brings the devbox packages back", old.Volume)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	n := nixVolume{Volume: nixVolumePrefix + hex.EncodeToString(b[:]), EngineID: id, Host: ep.Host}
	labels := map[string]string{NixVolumeLabel: "true"}
	MarkSetup(labels)
	if _, err := cli.CreateVolume(docker.CreateVolumeOptions{Name: n.Volume, Labels: labelTestRun(labels), Context: ctx}); err != nil {
		return "", err
	}
	j, err := json.Marshal(n)
	if err == nil {
		err = fsutil.WriteFile(home+project.NixVolumeExt, append(j, '\n'), 0o600)
	}
	if err != nil {
		RemoveVolume(ctx, cli, n.Volume)
		return "", err
	}
	if old != nil && old.EngineID != id {
		ui.WarnTo(log, "the machine is on another engine now: its Nix store starts empty · devbox global install in the machine brings the devbox packages back")
		if err := old.remove(ctx); err != nil {
			ui.WarnTo(log, "the old Nix store stays on %s (docker volume rm %s removes it there): %v", old.Host, old.Volume, err)
		}
	}
	return n.Volume, nil
}

// remove removes the volume on its engine; one that is gone is no error.
func (v *nixVolume) remove(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cli, err := NewClientAt(ctx, Endpoint{Host: v.Host, Source: SettingsSource})
	if err != nil {
		return err
	}
	return RemoveVolume(ctx, cli, v.Volume)
}

// RemoveNixVolume removes the Nix store of home from its engine, and the
// note of it; nothing without one. Its containers must be gone.
func RemoveNixVolume(ctx context.Context, home string) error {
	v, err := readNixVolume(home)
	if err != nil || v == nil {
		return err
	}
	if err := v.remove(ctx); err != nil {
		return fmt.Errorf("the Nix store of %s, volume %s: %w", home, v.Volume, err)
	}
	return os.Remove(home + project.NixVolumeExt)
}
