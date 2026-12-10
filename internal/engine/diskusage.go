package engine

import (
	"context"
	"errors"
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
