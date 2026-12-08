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

// ErrNoOutput is Output's error for a machine that is not there (any
// more): it has no output to show.
var ErrNoOutput = errors.New("the machine is not there")

// OutputOptions are what Output writes of a machine's output.
type OutputOptions struct {
	// Tail: only the last Tail lines; 0 all.
	Tail int
	// Follow: then what comes, until ctx is done or the machine stops.
	Follow bool
	// Since: only what it wrote from then on (to the second); zero: all.
	Since time.Time
	// Timestamps: each line begins with when it came (RFC 3339, to the
	// nanosecond) and a space.
	Timestamps bool
}

// outputter is a backend whose engine keeps its machines' output
// (Caps.Output).
type outputter interface {
	output(ctx context.Context, m *Machine, w io.Writer, o OutputOptions) error
}

// Output writes the output of m (Caps.Output: a container's, its init's,
// what `docker logs` shows) to w, its stdout and stderr as they came. A
// machine not there is ErrNoOutput; one whose engine does not keep it
// an error. Following ends with nil when ctx is done.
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
	opts := docker.LogsOptions{Context: ctx, Container: m.Name, OutputStream: w, ErrorStream: w,
		Stdout: true, Stderr: true, Follow: o.Follow, Timestamps: o.Timestamps, Tail: "all"}
	if o.Tail > 0 {
		opts.Tail = strconv.Itoa(o.Tail)
	}
	if !o.Since.IsZero() {
		opts.Since = o.Since.Unix()
	}
	err = cli.Logs(opts)
	var gone *docker.NoSuchContainer
	var de *docker.Error
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil && o.Follow:
		return nil
	case errors.As(err, &gone) || errors.As(err, &de) && de.Status == http.StatusNotFound:
		return ErrNoOutput
	}
	return fmt.Errorf("the output of the container %s: %w", m.Name, err)
}
