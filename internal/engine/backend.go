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

// Backends: vm (QEMU with the distro's kernel, default where possible) or
// container (the host's Docker/Podman). Both boot the same base with systemd.
const (
	BackendVM        = "vm"
	BackendContainer = "container"
)

// allBackends in setup's order, the default first.
var allBackends = []Backend{VMBackend{}, DockerBackend{}}

// Backends are the names of allBackends.
var Backends = func() []string {
	var ns []string
	for _, b := range allBackends {
		ns = append(ns, b.Name())
	}
	return ns
}()

// Registered are all backends, vm first (Backends).
func Registered() []Backend { return slices.Clone(allBackends) }

// vmReady: amd64 only, as q35 and the builder's kernel have no arm64 port yet
// (docs/dev/variants.md); else CanQEMU is false.
var vmReady = runtime.GOARCH == "amd64"

// NoMachinesHint tells a host with no engine and no usable KVM how to get one.
const NoMachinesHint = "install Docker or Podman, or make /dev/kvm usable (VT-x/AMD-V on in the firmware, sudo modprobe kvm_intel or kvm_amd, your user in group kvm)"

// ErrNoMachines: neither a container engine nor CanQEMU, so nothing can run or build.
var ErrNoMachines = errors.New("this host can run no machines: no container engine found and no usable /dev/kvm; " + NoMachinesHint)

// EngineEnv=EngineEnvVM builds vm bases in the builder VM even if the host has an engine.
const EngineEnv, EngineEnvVM = "VMCHAMP_ENGINE", "vm"

// BuildInVM tells whether $VMCHAMP_ENGINE is vm.
func BuildInVM() bool { return os.Getenv(EngineEnv) == EngineEnvVM }

// CheckEngineEnv refuses a $VMCHAMP_ENGINE other than vm or empty.
func CheckEngineEnv() error {
	if v := os.Getenv(EngineEnv); v != "" && v != EngineEnvVM {
		return fmt.Errorf("%s=%q is not a value vmchamp takes: the only one is %s (vm bases built in the builder VM)", EngineEnv, v, EngineEnvVM)
	}
	return nil
}

// HasEngine tells, without connecting, whether vmchamp would use a host engine.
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
	Caps() Caps
	// VM returns the machine called name, nil if there is none.
	VM(ctx context.Context, log io.Writer, name string) (*Machine, error)
	// Up creates and starts a machine; the name must be free.
	Up(ctx context.Context, log io.Writer, o UpOptions) error
	// Boot starts the stopped machine m, on a free ssh port if it has one.
	// A halted m (Machine.Halted) it continues if that is Resumable, else
	// it fails with a HaltedError.
	Boot(ctx context.Context, log io.Writer, m *Machine) error
	// Stop stops a machine that is alive (Machine.Alive), running or not;
	// it keeps everything, Boot starts it again.
	Stop(ctx context.Context, log io.Writer, name string) error
	// Down stops and deletes a machine. A missing one is not an error.
	Down(ctx context.Context, log io.Writer, name string) error
	// Exec runs a command in the running machine name, stdin empty.
	Exec(ctx context.Context, log io.Writer, name string, o ExecOptions) error
	// Stats says what the running machines names use; one that fails is
	// missing from the map.
	Stats(ctx context.Context, names []string) map[string]Usage
	// Machines are all its machines, a host engine's across all known engines.
	Machines(ctx context.Context) ([]Machine, error)
	// Resize applies the set sizes of s and labels to a stopped machine,
	// from the next start (see Resizable).
	Resize(ctx context.Context, log io.Writer, name string, s Sizes, labels map[string]string) error
}

// Sizes are what Backend.Resize changes; 0, "" or nil: unchanged.
type Sizes struct {
	CPUs, MemMiB, DiskGiB int
	Nested, Balloon       *bool
	// USB, if not nil, gives the vm an xHCI or takes it away
	// (UpOptions.USB), from the next boot.
	USB *bool
	// GPU, if not nil, is the vm's new setting gpu (UpOptions.GPU), from
	// the next boot.
	GPU *string
	// GPUMem, if not nil, is the vm's new setting gpu_memory in MiB
	// (0 the default), from the next boot.
	GPUMem  *int
	Network string // the network mode, from the next boot
	// Mounts, if not nil, are the vm's new volumes of the setting
	// mounts (UpOptions.Mounts), from the next boot.
	Mounts *[]string
}

// Resizable tells whether a stopped machine takes a new value of setting key
// without being recreated: its Caps.Sizes and the network mode (applied at
// every boot). A disk only grows; a running machine switches network via
// SwitchNetwork.
//
// A vm takes other mounts (the setting) at its next boot too: its
// virtiofs shares are made at each. A container's binds are fixed when
// it is made.
func Resizable(backend, key string) bool {
	if key == "mounts" || key == "usb" || key == "gpu" || key == "gpu_memory" {
		return CapsOf(backend).Kind == KindVM
	}
	return key == "network" || CapsOf(backend).Sizes.Has(key)
}

func BackendNamed(name string) (Backend, error) {
	for _, b := range allBackends {
		if b.Name() == name {
			return b, nil
		}
	}
	return nil, fmt.Errorf("unknown backend %q", name)
}

// Preflighter is a backend that checks the host before anything is built.
type Preflighter interface {
	Preflight(ctx context.Context) error
}

// OwnMachine tells whether m belongs to the setup at settingsDirs (the
// dirs of its rules files: the projects', the login machine's); only a
// shared container engine can hold other setups' or users' machines.
func OwnMachine(m *Machine, settingsDirs ...string) bool {
	if m.Caps().HostEngine {
		return OwnContainer(m, settingsDirs...)
	}
	return true
}

// BackendOf is m's backend, a container's bound to the engine it was listed on.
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

// Resize of a container changes only its network, in place; it has no sizes.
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
