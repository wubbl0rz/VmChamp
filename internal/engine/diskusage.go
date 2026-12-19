package engine

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// DiskUser is a backend that can tell what a machine's own disk takes on
// the host (rm shows it).
type DiskUser interface {
	DiskUsage(ctx context.Context, name string) (int64, error)
}

// containerSizeTimeout bounds the engine's count of a container's writable
// layer, which can take a while on a big one.
const containerSizeTimeout = 2 * time.Second

// TreeSizeTimeout bounds a TreeSize walk where a size is only worth
// showing if it comes quickly.
const TreeSizeTimeout = 5 * time.Second

// MachineUsage is what m's own disk takes on the host: a vm's files under
// its machine dir by blocks (not the shared base), a container's writable
// layer. An error (or a backend that cannot tell) means no size.
func MachineUsage(ctx context.Context, m *Machine) (int64, error) {
	d, ok := BackendOf(m).(DiskUser)
	if !ok {
		return 0, errors.ErrUnsupported
	}
	return d.DiskUsage(ctx, m.Name)
}

// DiskUsage is the allocated size of the files in the machine dir of name.
func (VMBackend) DiskUsage(ctx context.Context, name string) (int64, error) {
	dir, err := vmDir(name)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, TreeSizeTimeout)
	defer cancel()
	return TreeSize(ctx, dir)
}

// DiskUsage is the size of the container's writable layer (SizeRw).
func (b DockerBackend) DiskUsage(ctx context.Context, name string) (int64, error) {
	ctx, cancel := context.WithTimeout(b.bind(ctx), containerSizeTimeout)
	defer cancel()
	cli, err := dockerClient(ctx)
	if err != nil {
		return 0, err
	}
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Size: true, Context: ctx})
	if err != nil {
		return 0, err
	}
	return c.SizeRw, nil
}

// Disk is what a machine's own disk takes on the host by blocks (Used) and,
// for a vm, its virtual size (Size; 0 for a container, which has no own).
type Disk struct{ Used, Size int64 }

// DiskSizer is a backend that tells cheaply what the own disks of its
// machines take (ls, status): no walk of a tree, one engine call at most.
type DiskSizer interface {
	DiskSizes(ctx context.Context, names []string) map[string]Disk
}

// DiskSizes is each vm's own overlay on the shared base and feature layers
// (root.qcow2): its allocated blocks and virtual size, from its header.
func (VMBackend) DiskSizes(_ context.Context, names []string) map[string]Disk {
	out := map[string]Disk{}
	for _, name := range names {
		dir, err := vmDir(name)
		if err != nil {
			continue
		}
		if chain, err := DiskChain(filepath.Join(dir, vmOverlayFile)); err == nil && len(chain) > 0 {
			out[name] = Disk{Used: chain[0].Allocated, Size: chain[0].Size}
		}
	}
	return out
}

// DiskSizes is each container's writable layer (SizeRw), from one list
// call; none when the engine takes longer than containerSizeTimeout.
func (b DockerBackend) DiskSizes(ctx context.Context, names []string) map[string]Disk {
	out := map[string]Disk{}
	if len(names) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(b.bind(ctx), containerSizeTimeout)
	defer cancel()
	cli, err := dockerClient(ctx)
	if err != nil {
		return out
	}
	cs, err := cli.ListContainers(docker.ListContainersOptions{
		All: true, Size: true, Filters: map[string][]string{"name": names}, Context: ctx,
	})
	if err != nil {
		return out
	}
	for _, c := range cs {
		for _, n := range c.Names {
			// The name filter matches parts of names too.
			if n = strings.TrimPrefix(n, "/"); slices.Contains(names, n) {
				out[n] = Disk{Used: c.SizeRw}
			}
		}
	}
	return out
}
