package engine

import (
	"context"
	"errors"
	"fmt"
	"io"

	docker "github.com/fsouza/go-dockerclient"
)

// Connect returns the host's engine (NewClient) to build a container's
// image with, a description of it, and close, to call once done with it.
// A container runs on the host's engine, so it is built there too: no
// builder VM stands in (that is the vm backend's, ConnectVM). Until close,
// other vmchamp runs that connect to the same engine wait (LockHost).
func Connect(ctx context.Context, log io.Writer) (cli *docker.Client, desc string, close func(), err error) {
	if BuildInVM() {
		return nil, "", nil, errors.New("the container backend runs on the host's engine, not on VMCHAMP_ENGINE=vm")
	}
	cli, err = NewClient(ctx)
	if err != nil {
		return nil, "", nil, connectError(err, errors.Is(err, ErrNoEngine) && CanQEMU())
	}
	unlock, err := LockHost(ctx, log, cli)
	if err != nil {
		return nil, "", nil, err
	}
	return cli, cli.Endpoint(), unlock, nil
}

// connectError is the container backend's error (Connect, dockerClient)
// after NewClient failed with err, canVM whether vm machines run here
// (VMHost.OK). Without an engine and without VMs no machine runs on this
// host at all: ErrNoMachines says what helps (still errors.Is
// ErrNoEngine, for those that take no engine as no machines); with VMs,
// ErrNoEngine stays (the vm backend is the other way).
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

// useBuilder tells whether ConnectVM builds in the builder VM after
// NewClient failed with err, canVM whether vm machines run here
// (VMHost.OK); if not, the error to return. The builder stands in for no
// engine, and for a default socket that does not answer
// (ErrDefaultEngineDown), but not for an engine the user named
// ($DOCKER_HOST, a docker context): that error is theirs
// to fix. Without VMs the real error stays.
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
