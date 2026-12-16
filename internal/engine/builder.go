package engine

import (
	"context"
	"errors"
	"fmt"
	"io"

	docker "github.com/fsouza/go-dockerclient"
)

// Connect returns the host's engine for a container build, its description
// and close; containers run there, so no builder VM stands in. Other runs
// on the same engine wait until close (LockHost).
func Connect(ctx context.Context, log io.Writer) (cli *docker.Client, desc string, close func(), err error) {
	cli, err = Open(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	unlock, err := LockHost(ctx, log, cli)
	if err != nil {
		return nil, "", nil, err
	}
	return cli, cli.Endpoint(), unlock, nil
}

// Open is Connect without the host engine's lock, for what no build on
// that engine touches: one project's own images (rm under its machine
// lock). A start building a base elsewhere does not hold it up.
func Open(ctx context.Context) (*docker.Client, error) {
	if BuildInVM() {
		return nil, errors.New("the container backend runs on the host's engine, not on VMCHAMP_ENGINE=vm")
	}
	cli, err := NewClient(ctx)
	if err != nil {
		return nil, connectError(err, errors.Is(err, ErrNoEngine) && CanQEMU())
	}
	return cli, nil
}

// connectError is the container backend's error after NewClient failed.
// Without an engine and without VMs nothing runs here: ErrNoMachines
// (still errors.Is ErrNoEngine); with VMs ErrNoEngine stays.
func connectError(err error, canVM bool) error {
	switch {
	case errors.Is(err, ErrNoEngine) && !canVM:
		return noMachinesError{}
	case PermissionDenied(err):
		return fmt.Errorf("%w; %s", err, permissionHint(err))
	}
	if ep, ok := DownEndpoint(err); ok && ep.Source == SettingsSource {
		// The machine's engine: no other stands in.
		return fmt.Errorf("%w; the machine is on %s: %s", err, Describe(ep), StartHint(ep))
	}
	return err
}

// noMachinesError is ErrNoMachines that is also ErrNoEngine.
type noMachinesError struct{}

func (noMachinesError) Error() string   { return ErrNoMachines.Error() }
func (noMachinesError) Unwrap() []error { return []error{ErrNoMachines, ErrNoEngine} }

// useBuilder tells whether ConnectVM falls back to the builder VM after
// NewClient failed, else the error to return. It stands in for no engine,
// a silent default socket or a named one whose socket is gone (Docker
// Desktop quit), not for an engine the user named ($DOCKER_HOST, a docker
// context) that is there and fails: that error is theirs to fix.
func useBuilder(err error, canVM bool) (bool, error) {
	switch {
	case errors.Is(err, ErrNoEngine) && !canVM:
		return false, ErrNoMachines
	case errors.Is(err, ErrNoEngine), errors.Is(err, ErrDefaultEngineDown) && canVM:
		return true, nil
	}
	if PermissionDenied(err) {
		return false, fmt.Errorf("%w; %s", err, permissionHint(err))
	}
	return false, err
}
