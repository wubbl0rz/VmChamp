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

// The engines container machines run on (docs/dev/variants.md): rootful
// Docker and the user's own rootless Podman, with cgroup v2, on this
// host's kernel and seeing this host's files at the same paths. The
// machine user is the host user and /work and the home are bind mounts:
// an engine that remaps root (rootless Docker, userns-remap) makes them
// someone else's, an engine on another host or in a VM of its own
// (DOCKER_HOST=tcp://…, Docker Desktop, Colima) does not see them as
// they are, and rootful Podman is a third set of paths nobody tests.
// They are refused before any build (CheckEngine) and setup does not
// offer them (EngineCandidates). The engine may still build the vm
// backend's bases: that needs none of it.
//
// vmchamp in a container of its own may use an engine outside it on the
// same kernel: the host's socket mounted into it (docker-outside-of-
// docker). Its name is the outer host's, so it counts as elsewhere, but
// it is taken if it sees the dirs a machine mounts at the same paths
// (sharesFiles: start checks it). Docker in Docker (a Cloud
// Workstation: dockerd in vmchamp's own container) has this host's name.

// errRootfulPodman is engineRefusal of rootful Podman.
var errRootfulPodman = errors.New("rootful Podman is not supported for container machines: use your own rootless Podman (" + PodmanSocketUnit + "; vmchamp setup then offers it) or Docker")

// engineRefusal is why container machines cannot run on an engine of
// kind k, nil if they can or only sharesFiles can tell (an engine
// elsewhere on this kernel).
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

// local tells whether the engine runs on this host as vmchamp sees it:
// its devices (the tun device) and the user's limits are the ones here.
func (k engineKind) local() bool { return k.elsewhere == "" && localEngine() }

// CheckEngine tells why no container machine can run on the host's
// engine (engineRefusal; sharesFiles of dirs, the dirs a machine mounts,
// vmchamp's own first) or why none can start (the tun device:
// checkTun), before any build; nil without an engine (its absence is
// told elsewhere).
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
	if k.elsewhere != "" {
		if err := sharesFiles(ctx, cli, k, dirs); err != nil {
			return fmt.Errorf("engine %s: %w", cli.Endpoint(), err)
		}
	}
	return checkTun(k)
}

// probeDir is where sharesFiles' container has the dirs.
const probeDir = "/vmchamp-probe"

// sharesFiles tells whether the engine cli, elsewhere on this kernel,
// sees each of dirs as the same dir at the same path, nil if it does.
// The first dir is vmchamp's own: a file with random content is put
// there and read back through a container of the engine (made, never
// started: its mounts are read through the engine's archive API). Of
// each other dir (the project) the smallest file at its top, if any,
// is read back and compared. The container mounts them read-only by
// type bind, which makes no missing dir on the engine's host.
func sharesFiles(ctx context.Context, cli *docker.Client, k engineKind, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	notSeen := func(dir string, why error) error {
		return fmt.Errorf("the engine runs outside this host or container (it is %q, this is %q) and does not see %s as it is here (%v): container machines bind-mount the project and vmchamp's data from the engine's host; mount those into this container at the same paths as on the engine's host, or use an engine of this container", k.elsewhere, thisHostName(), dir, why)
	}
	imgs, err := cli.ListImages(docker.ListImagesOptions{Context: ctx})
	if err != nil {
		return fmt.Errorf("listing the images: %w", err)
	}
	if len(imgs) == 0 {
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

// smallestFile is the smallest regular file at the top of dir, up to
// 64 KiB, and its content; ok false if there is none.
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

// RootlessPodman tells whether the host's engine is rootless Podman,
// false without one.
func RootlessPodman(ctx context.Context) bool {
	podman, rootless, _ := EngineKindOf(ctx)
	return podman && rootless
}

// EngineKindOf tells whether the host's engine (this run's) is Podman
// and whether it runs rootless; ok false without one or if it does not
// answer. It asks the engine twice (info, version).
func EngineKindOf(ctx context.Context) (podman, rootless, ok bool) {
	cli, err := dockerClient(ctx)
	if err != nil {
		return false, false, false
	}
	k, err := kindOf(cli)
	if err != nil {
		return false, false, false
	}
	return k.podman, k.rootless, true
}

// EngineRefusal is what status says when container machines cannot run
// on the engine cli (engineRefusal), "" if they can or it does not say;
// elsewhere what it says of an engine outside this host on its kernel
// (docker-outside-of-docker), which status does not probe (it writes
// nothing): start checks that it sees the machine's dirs (sharesFiles).
func EngineRefusal(cli *docker.Client) (refusal, elsewhere string) {
	k, err := kindOf(cli)
	if err != nil {
		return "", ""
	}
	if err := engineRefusal(k); err != nil {
		return err.Error(), ""
	}
	if k.elsewhere != "" {
		return "", fmt.Sprintf("the engine runs outside this container (it is %q, this is %q): start checks that it sees the project and vmchamp's data at the same paths", k.elsewhere, thisHostName())
	}
	return "", ""
}
