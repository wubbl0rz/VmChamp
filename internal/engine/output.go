package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// ErrNoOutput is Output's error for a machine that no longer exists.
var ErrNoOutput = errors.New("the machine is not there")

// OutputOptions select what Output writes, like `docker logs`.
type OutputOptions struct {
	// Tail: only the last Tail lines; 0 all.
	Tail int
	// Follow: keep writing until ctx is done or the machine stops.
	Follow bool
	// Since: only output from then on (to the second); zero: all.
	Since time.Time
	// Timestamps: prefix each line with its RFC 3339 nanosecond time.
	Timestamps bool
}

// outputter is a backend whose engine keeps its machines' output (Caps.Output).
type outputter interface {
	output(ctx context.Context, m *Machine, w io.Writer, o OutputOptions) error
}

// Output writes m's stdout and stderr as `docker logs` shows them to w. A
// missing machine is ErrNoOutput; following ends with nil when ctx is done.
func Output(ctx context.Context, m *Machine, w io.Writer, o OutputOptions) error {
	b, ok := BackendOf(m).(outputter)
	if !ok {
		return fmt.Errorf("a machine of the backend %s keeps no output in its engine", m.Backend)
	}
	return b.output(ctx, m, w, o)
}

func (b DockerBackend) output(ctx context.Context, m *Machine, w io.Writer, o OutputOptions) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	// A container with a tty (dockerConfig) has one raw stream, not frames.
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{Context: ctx, ID: m.Name})
	if err != nil {
		return outputErr(m, err)
	}
	opts := docker.LogsOptions{Context: ctx, Container: m.Name, OutputStream: w, ErrorStream: w,
		Stdout: true, Stderr: true, Follow: o.Follow, Timestamps: o.Timestamps, Tail: "all",
		RawTerminal: c.Config != nil && c.Config.Tty}
	if o.Tail > 0 {
		opts.Tail = strconv.Itoa(o.Tail)
	}
	if !o.Since.IsZero() {
		opts.Since = o.Since.Unix()
	}
	err = cli.Logs(opts)
	if err == nil || ctx.Err() != nil && o.Follow {
		return nil
	}
	return outputErr(m, err)
}

// outputErr maps the engine's not-found to ErrNoOutput.
func outputErr(m *Machine, err error) error {
	var gone *docker.NoSuchContainer
	var de *docker.Error
	if errors.As(err, &gone) || errors.As(err, &de) && de.Status == http.StatusNotFound {
		return ErrNoOutput
	}
	return fmt.Errorf("the output of the container %s: %w", m.Name, err)
}
