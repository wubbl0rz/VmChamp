package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
)

// The backends a machine can run on: vm, a QEMU VM with the distro's
// own kernel (the default where the host can run it), or docker, a
// container of the host's engine (Docker, Podman), for hosts that
// cannot. Both boot the same base image with systemd.
const (
	BackendVM        = "vm"
	BackendContainer = "container"
)

// allBackends are all backends, in the order setup offers them (the
// default first where it runs).
var allBackends = []Backend{VMBackend{}, DockerBackend{}}

// Backends are the names of all backends (allBackends).
var Backends = func() []string {
	var ns []string
	for _, b := range allBackends {
		ns = append(ns, b.Name())
	}
	return ns
}()

// Registered are all backends, vm first (Backends).
func Registered() []Backend { return slices.Clone(allBackends) }

// vmReady: the vm backend can run machines on this architecture: amd64
// only (q35, the builder's kernel; arm64 has neither yet,
// docs/dev/variants.md). Else CanQEMU is false: setup does not offer
// vm, settings.Parse refuses it (NoVMsReason says why).
var vmReady = runtime.GOARCH == "amd64"

// NoMachinesHint is what makes a host without a container engine and
// without VMs run machines.
const NoMachinesHint = "install Docker or Podman, or make /dev/kvm usable (VT-x/AMD-V on in the firmware, sudo modprobe kvm_intel or kvm_amd, your user in group kvm)"

// ErrNoMachines is a host with neither a container engine nor VMs
// (CanQEMU): no machine can run on it, and no image be built.
var ErrNoMachines = errors.New("this host can run no machines: no container engine found and no usable /dev/kvm; " + NoMachinesHint)

// EngineEnv is the variable that makes vm bases build in the builder VM
// although the host has an engine: its one value is EngineEnvVM.
const EngineEnv, EngineEnvVM = "VMCHAMP_ENGINE", "vm"

// BuildInVM tells whether $VMCHAMP_ENGINE says vm: vm bases build in the
// builder VM, never on the host's engine. CheckEngineEnv refuses every
// other value first.
func BuildInVM() bool { return os.Getenv(EngineEnv) == EngineEnvVM }

// CheckEngineEnv refuses a $VMCHAMP_ENGINE that is set to anything but
// vm (empty is unset): the host's commands check it before they run.
func CheckEngineEnv() error {
	if v := os.Getenv(EngineEnv); v != "" && v != EngineEnvVM {
		return fmt.Errorf("%s=%q is not a value vmchamp takes: the only one is %s (vm bases built in the builder VM)", EngineEnv, v, EngineEnvVM)
	}
	return nil
}

// HasEngine tells whether vmchamp would use a container engine of the
// host (one is configured or has its socket, and $VMCHAMP_ENGINE is not
// "vm"). It does not connect.
func HasEngine() bool {
	if BuildInVM() {
		return false
	}
	_, err := HostEndpoint()
	return !errors.Is(err, ErrNoEngine)
}

// Backend runs machines. Machine.Backend names the one a machine is on.
type Backend interface {
	Name() string
	// Caps are what its machines are and have.
	Caps() Caps
	// VM returns the machine called name, nil if there is none.
	VM(ctx context.Context, log io.Writer, name string) (*Machine, error)
	// Up creates and starts a machine; the name must be free.
	Up(ctx context.Context, log io.Writer, o UpOptions) error
	// Boot starts the stopped machine m, on a free ssh port if it has one.
	Boot(ctx context.Context, log io.Writer, m *Machine) error
	// Stop stops a running machine; it keeps everything, Boot starts it again.
	Stop(ctx context.Context, log io.Writer, name string) error
	// Down stops and deletes a machine. A missing one is not an error.
	Down(ctx context.Context, log io.Writer, name string) error
	// Exec runs a command in the running machine name, stdin empty.
	Exec(ctx context.Context, log io.Writer, name string, o ExecOptions) error
	// Stats says what the running machines names use; one that fails is
	// missing from the map.
	Stats(ctx context.Context, names []string) map[string]Usage
	// Machines are all its machines: a host engine's (Caps.HostEngine)
	// on every engine vmchamp knows, each with its Engine.
	Machines(ctx context.Context) ([]Machine, error)
	// Resize gives the stopped machine name the sizes of s that are set
	// and sets labels (the new SettingLabels), from the next start. What
	// a backend changes so: Resizable.
	Resize(ctx context.Context, log io.Writer, name string, s Sizes, labels map[string]string) error
}

// Sizes are what Backend.Resize changes; 0, "" or nil: unchanged.
type Sizes struct {
	CPUs, MemMiB, DiskGiB int
	Nested, Balloon       *bool
	Network               string // the network mode, from the next boot
}

// Resizable tells whether a stopped machine of backend takes a new value
// of the setting key (settings.Settings.VM) without a new machine: its
// sizes (Caps.Sizes) and its network mode do. A disk
// only grows: a smaller one is a new machine on every backend. A vm's
// network mode is the host's side (netd, the NIC or vsock) and what Setup
// and vmchamp-boot write in it, at every boot; a container's is whether
// its netd runs and its policy (every container has the tun device). A
// running machine changes between internet, all and filtered without
// either (LiveNetwork, SwitchNetwork).
func Resizable(backend, key string) bool {
	return key == "network" || CapsOf(backend).Sizes.Has(key)
}

// BackendNamed returns the backend of that name (Backends).
func BackendNamed(name string) (Backend, error) {
	for _, b := range allBackends {
		if b.Name() == name {
			return b, nil
		}
	}
	return nil, fmt.Errorf("unknown backend %q", name)
}

// Preflighter is a backend that checks the host before anything is
// built for a machine of it (start, setup).
type Preflighter interface {
	Preflight(ctx context.Context) error
}

// OwnMachine tells whether m is of the setup whose projects' settings
// are in settingsDir (project.SettingsDir): a container's engine may
// hold another setup's or user's (OwnContainer); other machines are
// the user's own.
func OwnMachine(m *Machine, settingsDir string) bool {
	if m.Caps().HostEngine {
		return OwnContainer(m, settingsDir)
	}
	return true
}

// BackendOf is the backend m runs on: vm unless it is a container, on
// the engine it was listed on.
func BackendOf(m *Machine) Backend {
	if b, ok := swapped[m.Backend]; ok {
		return b // a test's (SwapBackend)
	}
	if m.Backend == BackendContainer {
		if m.Engine.Host != "" {
			return DockerBackendAt(m.Engine)
		}
		return DockerBackend{}
	}
	return VMBackend{}
}

// Sh runs script with sh -c in b's running machine name, as root.
func Sh(ctx context.Context, b Backend, log io.Writer, name, script string) error {
	return b.Exec(ctx, log, name, ExecOptions{Command: []string{"sh", "-c", script}})
}

// Resize of a container: only its network (any change, in place); it
// has no sizes.
func (b DockerBackend) Resize(ctx context.Context, log io.Writer, name string, s Sizes, labels map[string]string) error {
	ctx = b.bind(ctx)
	if s.CPUs != 0 || s.MemMiB != 0 || s.DiskGiB != 0 || s.Nested != nil || s.Balloon != nil || s.Network == "" {
		return errors.New("a container has no sizes")
	}
	if !slices.Contains(b.Caps().Networks(true), s.Network) {
		return fmt.Errorf("no network mode %q", s.Network)
	}
	m, err := b.VM(ctx, log, name)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("no container %s", name)
	}
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	return setNetwork(eng, name, s.Network)
}
