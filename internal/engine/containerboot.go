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

// The container boot step (bootMounts) is the only process in a machine with
// CAP_SYS_ADMIN, so it must not run anything root in the machine could have
// replaced (the image's sh or mount). It runs vmchamp's static binary from a
// read-only volume: root inside cannot write it (EROFS), remount it (no
// CAP_SYS_ADMIN), unmount, rename or remove it (EBUSY), nor mount over it.
//
// A volume rather than a bind mount, because the engine may not see the
// client's files (a tcp:// engine, Docker Desktop's VM). One volume per binary
// hash, never changed once filled. Filling, use and pruning take turns
// under a per-engine lock (bootLock), since a pruned volume about to be
// mounted would be recreated empty.

const (
	bootVolumeDir = plan.GuestBinDir
	bootVolumeBin = plan.GuestBinName
	// bootVolumeDone follows bootVolumeBin in the archive: without it the fill was incomplete.
	bootVolumeDone = "complete"
	// BootVolumeLabel ("true") marks the boot volumes.
	BootVolumeLabel = "vmchamp.boot"
	// bootVolumePrefix starts their names.
	bootVolumePrefix = "vmchamp-boot-"
)

// bootMounts runs ContainerBoot privileged in a just-started container.
var bootMounts = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-boot"}

// userLimitsCmd runs ContainerLimits privileged at each start on rootless Podman.
var userLimitsCmd = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-limits"}

func bootVolumeName(b []byte) string {
	h := sha256.Sum256(b)
	return bootVolumePrefix + hex.EncodeToString(h[:])[:16]
}

func bootVolumeMount(name string) docker.HostMount {
	return docker.HostMount{Type: "volume", Source: name, Target: bootVolumeDir, ReadOnly: true,
		VolumeOptions: &docker.VolumeOptions{NoCopy: true}}
}

// engineArch maps GOARCH to the engine Info's architecture name.
var engineArch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}

// ensureBootVolume makes sure this vmchamp's boot volume exists and is
// filled (via a never-started container of image). It returns holding the
// boot lock so no prune takes the volume before the caller's container is
// created; unlock then.
func ensureBootVolume(ctx context.Context, cli *docker.Client, image string) (name string, unlock func(), err error) {
	info, err := cli.Info()
	if err != nil {
		return "", nil, fmt.Errorf("asking the engine about itself: %w", err)
	}
	// The machine's arch is the engine's; "" (not told): the host's.
	arch := runtime.GOARCH
	if info.Architecture != "" {
		arch = goArch(info.Architecture)
	}
	if info.OSType != "" && info.OSType != "linux" || arch == "" {
		return "", nil, fmt.Errorf("the engine runs %s/%s: its machines boot with vmchamp, built for linux/amd64 or linux/arm64 only (see vmchamp internal container-boot)", info.OSType, info.Architecture)
	}
	// Static: the machine has another libc.
	path, err := GuestBinary(arch)
	if err != nil {
		return "", nil, fmt.Errorf("a machine on Docker boots with vmchamp: %w", err)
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
	// Recorded as filled: skip the look inside, which costs half a second on Podman.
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

// bootLock takes the engine's boot lock; filled is the path of its filled-volume record.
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

// bootVolumeFilled is v's record: name plus creation time, so a recreated volume differs.
func bootVolumeFilled(v *docker.Volume) string {
	return v.Name + " " + v.CreatedAt.UTC().Format(time.RFC3339Nano)
}

func readFilled(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// writeFilled records a filled boot volume; failure only costs a look inside next time.
func writeFilled(path, rec string) {
	tmp := path + ".tmp"
	if os.WriteFile(tmp, []byte(rec+"\n"), 0o644) == nil {
		os.Rename(tmp, path)
	}
}

// fillBootVolume creates the volume and copies bin into it through a
// temporary container of image, unless bootVolumeDone is already there.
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

// pruneBootVolumes removes unused boot volumes except keep (the engine refuses used ones).
func pruneBootVolumes(ctx context.Context, cli *docker.Client, keep string) {
	unlock, _, err := bootLock(ctx, cli)
	if err != nil {
		return
	}
	defer unlock()
	pruneBootVolumesLocked(ctx, cli, keep)
}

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
