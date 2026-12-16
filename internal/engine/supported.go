package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	docker "github.com/fsouza/go-dockerclient"
)

// Container machines run on rootful Docker or the user's rootless Podman,
// with cgroup v2, on this kernel, seeing this host's files at the same
// paths (docs/dev/variants.md): /work and the home are bind mounts owned by
// the host user, which a root-remapping engine or one in another VM/host
// breaks. Other engines are refused before any build (CheckEngine) but may
// still build vm bases. An engine outside vmchamp's own container on the
// same kernel (docker-outside-of-docker) is allowed if sharesFiles passes.

// errRootfulPodman is engineRefusal of rootful Podman.
var errRootfulPodman = errors.New("rootful Podman is not supported for container machines: use your own rootless Podman (" + PodmanSocketUnit + "; vmchamp setup then offers it) or Docker")

// engineRefusal is why container machines cannot run on k; nil if they can
// or only sharesFiles can tell.
func engineRefusal(k engineKind) error {
	switch {
	case k.rootless && !k.podman:
		return errors.New("rootless Docker is not supported: the files of /work and the home would not be the user's in the machine; use a rootful Docker or rootless Podman")
	case k.usernsRemap && !k.podman:
		return errors.New("Docker with userns-remap is not supported: the files of /work and the home would not be the user's in the machine (nobody's); use a Docker without it, or rootless Podman")
	case k.podman && !k.rootless:
		return errRootfulPodman
	case k.elsewhere != "" && k.otherKernel:
		return fmt.Errorf("the engine runs on another host or in a VM of its own (it is %q, this host is %q): container machines share /work and the home from this host's files; use Docker or rootless Podman on this host", k.elsewhere, thisHostName())
	case k.cgroup1:
		return errors.New("this host has no cgroup v2 (/sys/fs/cgroup is cgroup v1): container machines need it; boot with systemd.unified_cgroup_hierarchy=1 (the default since Debian 11, Ubuntu 21.10, RHEL 9), or use the vm backend")
	}
	return nil
}

// local: the engine's devices (tun) and the user's limits are this host's.
func (k engineKind) local() bool { return k.elsewhere == "" && localEngine() }

// CheckEngine tells, before any build, why no container machine can run or
// start on the host's engine. dirs are the dirs a machine mounts, vmchamp's
// own first. nil without an engine (reported elsewhere).
func CheckEngine(ctx context.Context, dirs ...string) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return nil
	}
	k, err := kindOf(cli)
	if err != nil {
		return nil
	}
	if err := engineRefusal(k); err != nil {
		return fmt.Errorf("engine %s: %w", cli.Endpoint(), err)
	}
	if k.elsewhere != "" || OnMac() {
		if err := sharesFiles(ctx, cli, k, dirs); err != nil {
			return fmt.Errorf("engine %s: %w", cli.Endpoint(), err)
		}
	}
	return checkTun(k)
}

// probeDir is where sharesFiles' container has the dirs.
const probeDir = "/vmchamp-probe"

// sharesFiles checks that cli, elsewhere on this kernel, sees each of dirs at
// the same path: a random marker in dirs[0] and the smallest top-level file
// of the others are read back through a never-started container's archive
// API. Read-only type=bind mounts so no missing dir is created on its host.
func sharesFiles(ctx context.Context, cli *docker.Client, k engineKind, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	notSeen := func(dir string, why error) error {
		if k.elsewhere == "" && OnMac() {
			return fmt.Errorf("the VM of the engine does not see %s as it is on this Mac (%v): container machines bind-mount the project and the vmchamp data; share that folder with the engine (Colima: mounts in ~/.colima/default/colima.yaml, then colima restart; OrbStack and Docker Desktop: their file sharing settings)", dir, why)
		}
		return fmt.Errorf("the engine runs outside this host or container (it is %q, this is %q) and does not see %s as it is here (%v): container machines bind-mount the project and the vmchamp data from the engine's host; mount those into this container at the same paths as on the engine's host, or use an engine of this container", k.elsewhere, thisHostName(), dir, why)
	}
	imgs, err := cli.ListImages(docker.ListImagesOptions{Context: ctx})
	if err != nil {
		return fmt.Errorf("listing the images: %w", err)
	}
	if len(imgs) == 0 {
		if k.elsewhere == "" && OnMac() {
			// A new engine: the first base build pulls one, the next start looks.
			return nil
		}
		return notSeen(dirs[0], errors.New("the engine has no image to look with"))
	}
	if err := os.MkdirAll(dirs[0], 0o700); err != nil {
		return err
	}
	want := make([]byte, 16)
	rand.Read(want)
	marker := ".engine-probe-" + hex.EncodeToString(want[:6])
	mpath := filepath.Join(dirs[0], marker)
	if err := os.WriteFile(mpath, want, 0o600); err != nil {
		return err
	}
	defer os.Remove(mpath)
	type probe struct {
		i    int
		name string
		want []byte
	}
	probes := []probe{{0, marker, want}}
	host := &docker.HostConfig{NetworkMode: "none"}
	if k.selinux {
		host.SecurityOpt = []string{selinuxOpt}
	}
	for i, d := range dirs {
		host.Mounts = append(host.Mounts, docker.HostMount{Type: "bind", Source: d, Target: fmt.Sprintf("%s/%d", probeDir, i), ReadOnly: true})
		if i == 0 {
			continue
		}
		if name, b, ok := smallestFile(d); ok {
			probes = append(probes, probe{i, name, b})
		}
	}
	c, err := cli.CreateContainer(docker.CreateContainerOptions{
		Context:    ctx,
		Config:     &docker.Config{Image: imgs[0].ID, NetworkDisabled: true, Entrypoint: []string{"/vmchamp-probe-never-runs"}},
		HostConfig: host,
	})
	if err != nil {
		return notSeen(dirs[0], err)
	}
	defer cli.RemoveContainer(docker.RemoveContainerOptions{ID: c.ID, Force: true, Context: context.WithoutCancel(ctx)})
	for _, p := range probes {
		var buf bytes.Buffer
		err := cli.DownloadFromContainer(c.ID, docker.DownloadFromContainerOptions{
			Context: ctx, OutputStream: &buf, Path: fmt.Sprintf("%s/%d/%s", probeDir, p.i, p.name)})
		if err != nil {
			return notSeen(dirs[p.i], err)
		}
		got, err := tarFile(&buf, 64<<10)
		if err != nil {
			return notSeen(dirs[p.i], err)
		}
		if got != string(p.want) {
			return notSeen(dirs[p.i], fmt.Errorf("its %s differs", p.name))
		}
	}
	return nil
}

// smallestFile is the smallest regular file (up to 64 KiB) at the top of dir.
func smallestFile(dir string) (name string, b []byte, ok bool) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, false
	}
	size := int64(64 << 10)
	for _, e := range es {
		if !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Size() > size {
			continue
		}
		name, size = e.Name(), fi.Size()
	}
	if name == "" {
		return "", nil, false
	}
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		return "", nil, false
	}
	defer f.Close()
	b, err = io.ReadAll(io.LimitReader(f, 64<<10))
	return name, b, err == nil
}

// EngineCapsOf asks the host's engine (info, version) whether it is Podman
// and rootless; zero (rootful Docker) if there is none or it does not answer.
func EngineCapsOf(ctx context.Context) EngineCaps {
	cli, err := dockerClient(ctx)
	if err != nil {
		return EngineCaps{}
	}
	k, err := kindOf(cli)
	if err != nil {
		return EngineCaps{}
	}
	return EngineCaps{Podman: k.podman, Rootless: k.rootless}
}

// EngineRefusal is status's text for engineRefusal, and elsewhere a note on
// an engine outside this container, which status does not probe (it writes
// nothing; start runs sharesFiles).
func EngineRefusal(cli *docker.Client) (refusal, elsewhere string) {
	k, err := kindOf(cli)
	if err != nil {
		return "", ""
	}
	if err := engineRefusal(k); err != nil {
		return err.Error(), ""
	}
	if k.elsewhere != "" {
		return "", fmt.Sprintf("the engine runs outside this container (it is %q, this is %q): start checks that it sees the project and the vmchamp data at the same paths", k.elsewhere, thisHostName())
	}
	return "", ""
}
