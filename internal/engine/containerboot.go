package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The boot step of a machine on Docker (bootMounts) is the one process
// in it with CAP_SYS_ADMIN, so it runs nothing of the machine's own: not
// the image's sh or mount, which root in the machine may have replaced
// (they would run with all capabilities at the next start). It is this
// vmchamp's static binary (as for the bootstrap's init), `vmchamp
// container-boot` (ContainerBoot), from bootVolumeDir: a Docker volume
// mounted read-only. Root in the machine cannot write it (EROFS), remount
// it (no CAP_SYS_ADMIN), unmount, rename or remove it (a mount point,
// EBUSY), nor mount over it.
//
// A volume, not a bind mount of the host's binary: the engine may be on
// another host (DOCKER_HOST=ssh://, tcp://) or in a VM of its own (Docker
// Desktop), which does not see the client's files. vmchamp copies itself
// into it with the archive API, the same everywhere. One volume per
// vmchamp binary (bootVolumeName: by its SHA-256), filled before the first
// container uses it, never changed after; volumes no container uses any
// more go when a machine is made or removed (pruneBootVolumes). Filling,
// using (until the container is made) and pruning take turns under a
// lock per engine (bootLock): a prune must not take a volume a new
// container is about to mount (the engine would make it anew, empty).

const (
	// bootVolumeDir is where the boot volume is in a machine.
	bootVolumeDir = plan.GuestBinDir
	// bootVolumeBin is vmchamp in the boot volume.
	bootVolumeBin = plan.GuestBinName
	// bootVolumeDone is written after bootVolumeBin, in the same archive:
	// a volume without it was not filled completely.
	bootVolumeDone = "complete"
	// BootVolumeLabel ("true") marks the boot volumes.
	BootVolumeLabel = "vmchamp.boot"
	// bootVolumePrefix starts their names.
	bootVolumePrefix = "vmchamp-boot-"
)

// bootMounts is what startContainer runs privileged in a container that
// just started (containerInit waits for it): ContainerBoot.
var bootMounts = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-boot"}

// userLimitsCmd is what startContainer runs privileged in a machine on
// rootless Podman each time it starts, with the limits as arguments:
// ContainerLimits.
var userLimitsCmd = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-limits"}

// bootVolumeName is the name of the boot volume of the binary b.
func bootVolumeName(b []byte) string {
	h := sha256.Sum256(b)
	return bootVolumePrefix + hex.EncodeToString(h[:])[:16]
}

// bootVolumeMount is the mount of the boot volume name in a machine.
func bootVolumeMount(name string) docker.HostMount {
	return docker.HostMount{Type: "volume", Source: name, Target: bootVolumeDir, ReadOnly: true,
		VolumeOptions: &docker.VolumeOptions{NoCopy: true}}
}

// engineArch is GOARCH as the engine's Info says its architecture.
var engineArch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}

// ensureBootVolume makes sure the engine cli has the boot volume of this
// vmchamp, filled, and returns its name. image is any image there: a
// container of it (never started) fills the volume. It returns holding
// the engine's boot lock (bootLock), so that no prune (pruneBootVolumes,
// of a machine removed meanwhile) takes the volume before the caller's
// container uses it: unlock once it is made. Runs on the same engine
// take turns, so none sees a volume half full.
func ensureBootVolume(ctx context.Context, cli *docker.Client, image string) (name string, unlock func(), err error) {
	info, err := cli.Info()
	if err != nil {
		return "", nil, fmt.Errorf("asking the engine about itself: %w", err)
	}
	if info.OSType != "" && info.OSType != "linux" || info.Architecture != "" && info.Architecture != engineArch[runtime.GOARCH] && info.Architecture != runtime.GOARCH {
		return "", nil, fmt.Errorf("the engine runs %s/%s, this vmchamp is linux/%s: its machines boot with this vmchamp's own binary (see vmchamp internal container-boot)", info.OSType, info.Architecture, runtime.GOARCH)
	}
	// Static, as for the bootstrap's init: the machine has another libc.
	path, err := initBinary()
	if err != nil {
		return "", nil, fmt.Errorf("a machine on Docker boots with this vmchamp's own binary: %w", err)
	}
	bin, err := os.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("the boot binary: %w", err)
	}
	name = bootVolumeName(bin)
	unlock, filled, err := bootLock(ctx, cli)
	if err != nil {
		return "", nil, err
	}
	// Filled before (bootVolumeFilled): no container to look into it,
	// which takes half a second on Podman at every new machine.
	if v, err := cli.InspectVolume(name); err == nil && readFilled(filled) == bootVolumeFilled(v) {
		return name, unlock, nil
	}
	if err := fillBootVolume(ctx, cli, image, name, bin); err != nil {
		unlock()
		return "", nil, err
	}
	if v, err := cli.InspectVolume(name); err == nil {
		writeFilled(filled, bootVolumeFilled(v))
	}
	return name, unlock, nil
}

// bootLock takes the boot lock of the engine cli: filling, using and
// pruning its boot volumes take turns. filled is the file of its record
// of a filled volume.
func bootLock(ctx context.Context, cli *docker.Client) (unlock func(), filled string, err error) {
	id, err := EngineID(cli)
	if err != nil {
		return nil, "", err
	}
	dir, err := lockDir()
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	base := filepath.Join(dir, "boot-"+string(HostEngine(id)))
	unlock, err = LockFile(ctx, base+".lock", nil)
	if err != nil {
		return nil, "", err
	}
	return unlock, base + ".filled", nil
}

// bootVolumeFilled is what records that the volume v is filled: its name
// and when it was made (one removed and made again is another).
func bootVolumeFilled(v *docker.Volume) string {
	return v.Name + " " + v.CreatedAt.UTC().Format(time.RFC3339Nano)
}

// readFilled reads the record of a filled boot volume, "" if none.
func readFilled(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// writeFilled records a filled boot volume; it does not matter if that
// fails (the next machine looks into the volume again).
func writeFilled(path, rec string) {
	tmp := path + ".tmp"
	if os.WriteFile(tmp, []byte(rec+"\n"), 0o644) == nil {
		os.Rename(tmp, path)
	}
}

// fillBootVolume makes the volume name and copies bin into it, unless it
// is complete already (bootVolumeDone), through a container of image that
// is made for it and removed again.
func fillBootVolume(ctx context.Context, cli *docker.Client, image, name string, bin []byte) error {
	if _, err := cli.CreateVolume(docker.CreateVolumeOptions{Name: name, Labels: labelTestRun(map[string]string{BootVolumeLabel: "true"}), Context: ctx}); err != nil {
		return fmt.Errorf("making the volume %s: %w", name, err)
	}
	const at = "/v"
	c, err := cli.CreateContainer(docker.CreateContainerOptions{
		Context: ctx,
		Config: &docker.Config{Image: image, Entrypoint: []string{at + "/" + bootVolumeBin}, Labels: map[string]string{BootVolumeLabel: "true"},
			NetworkDisabled: true},
		HostConfig: &docker.HostConfig{NetworkMode: "none",
			Mounts: []docker.HostMount{{Type: "volume", Source: name, Target: at, VolumeOptions: &docker.VolumeOptions{NoCopy: true}}}},
	})
	if err != nil {
		return fmt.Errorf("filling the volume %s: %w", name, err)
	}
	defer cli.RemoveContainer(docker.RemoveContainerOptions{ID: c.ID, Force: true, Context: context.WithoutCancel(ctx)})
	var buf bytes.Buffer
	err = cli.DownloadFromContainer(c.ID, docker.DownloadFromContainerOptions{
		Path: at + "/" + bootVolumeDone, OutputStream: &limitWriter{w: &buf, left: 64 << 10}, Context: ctx,
	})
	if err == nil {
		return nil
	}
	var de *docker.Error
	if !errors.As(err, &de) || de.Status != http.StatusNotFound {
		return fmt.Errorf("looking into the volume %s: %w", name, err)
	}
	var a bytes.Buffer
	tw := tar.NewWriter(&a)
	now := time.Now()
	for _, f := range []struct {
		name string
		data []byte
	}{{bootVolumeBin, bin}, {bootVolumeDone, []byte(strconv.Itoa(len(bin)) + "\n")}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o555, Size: int64(len(f.data)), Uid: 0, Gid: 0, ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := cli.UploadToContainer(c.ID, docker.UploadToContainerOptions{InputStream: &a, Path: at, Context: ctx}); err != nil {
		return fmt.Errorf("filling the volume %s: %w", name, err)
	}
	return nil
}

// pruneBootVolumes removes the boot volumes no container uses (the engine
// refuses the others) but keep, under the engine's boot lock (bootLock).
func pruneBootVolumes(ctx context.Context, cli *docker.Client, keep string) {
	unlock, _, err := bootLock(ctx, cli)
	if err != nil {
		return
	}
	defer unlock()
	pruneBootVolumesLocked(ctx, cli, keep)
}

// pruneBootVolumesLocked is pruneBootVolumes with the boot lock held.
func pruneBootVolumesLocked(ctx context.Context, cli *docker.Client, keep string) {
	vs, err := cli.ListVolumes(docker.ListVolumesOptions{Filters: map[string][]string{"label": {BootVolumeLabel + "=true"}}, Context: ctx})
	if err != nil {
		return
	}
	for _, v := range vs {
		if v.Name != keep {
			cli.RemoveVolumeWithOptions(docker.RemoveVolumeOptions{Name: v.Name, Context: ctx})
		}
	}
}
