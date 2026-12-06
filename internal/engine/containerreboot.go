package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// RebootStopper is a backend whose machine stops when it reboots inside,
// instead of booting anew: a container. Its systemd lacks CAP_SYS_BOOT,
// so its reboot(2) fails and it just exits, as for poweroff.
type RebootStopper interface {
	// RebootedStopped tells whether the machine name is stopped because
	// it rebooted inside.
	RebootedStopped(ctx context.Context, name string) (bool, error)
}

// shutdownFileMax bounds what RebootedStopped reads of plan.ShutdownFile:
// the machine writes it.
const shutdownFileMax = 4 << 10

// RebootedStopped tells whether the container name is stopped (exited or
// created, not running, paused or restarting) and its plan.ShutdownFile,
// in its own layer, says "reboot": only a reboot inside writes that (stop
// is a halt), and every boot removes it. A container that is gone, or
// has no such file (a crash, docker kill), is not.
func (b DockerBackend) RebootedStopped(ctx context.Context, name string) (bool, error) {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return false, err
	}
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
	var gone *docker.NoSuchContainer
	if errors.As(err, &gone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if c.State.Running || c.State.Paused || c.State.Restarting {
		return false, nil
	}
	var buf bytes.Buffer
	err = cli.DownloadFromContainer(name, docker.DownloadFromContainerOptions{
		Path: plan.ShutdownFile, OutputStream: &limitWriter{w: &buf, left: shutdownFileMax + 4<<10}, Context: ctx,
	})
	var de *docker.Error
	if (errors.As(err, &de) && de.Status == http.StatusNotFound) || errors.As(err, &gone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	how, err := tarFile(&buf, shutdownFileMax)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(how) == "reboot", nil
}

// tarFile is the first entry of the tar r, a regular file of at most max
// bytes; anything else is "".
func tarFile(r io.Reader, max int64) (string, error) {
	tr := tar.NewReader(r)
	h, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if h.Typeflag != tar.TypeReg || h.Size > max {
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(tr, max))
	return string(b), err
}

// limitWriter writes to w up to left bytes, then fails.
type limitWriter struct {
	w    io.Writer
	left int
}

var errTooMuch = errors.New("more than expected")

func (l *limitWriter) Write(p []byte) (int, error) {
	if len(p) > l.left {
		return 0, errTooMuch
	}
	l.left -= len(p)
	return l.w.Write(p)
}
