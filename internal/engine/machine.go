package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// ProjectLabel marks a VM with the project directory it belongs to, so two
// projects with the same directory name do not take over each other's VM.
const ProjectLabel = "vmchamp.project"

// ProjectRealLabel is a machine's project directory as it resolved when
// the machine was made (the user's symlinks on the way followed once):
// what it mounts at /work. Each start resolves ProjectLabel's path again
// and refuses when it leads elsewhere. Not on a cloned or scratch
// machine (no project directory mounted).
const ProjectRealLabel = "vmchamp.project-real"

// ScratchLabel ("true") marks a scratch machine, which has no project
// directory (and no ProjectLabel).
const ScratchLabel = "vmchamp.scratch"

// SettingLabel is the label under which Up records a create-time setting
// (cpus, memory, nested, network, persist), named and valued like
// settings.Settings.VM (memory in MiB). A later start compares the settings
// with them and replaces the VM if they differ.
func SettingLabel(flag string) string { return "vmchamp." + flag }

type UpOptions struct {
	Name string // machine name
	// Hostname is the machine's hostname, for the container backend; a VM
	// gets it from plan.Setup.
	Hostname string
	Image    string            // Docker: the image in the engine
	Labels   map[string]string // ProjectLabel and whatever else to remember
	Volumes  []string          // host:guest[:ro]
	SSHPort  int               // host port on 127.0.0.1 for the VM's port 22
	CPUs     int               // 0 = the backend's default
	MemMiB   int               // 0 = the backend's default
	DiskGiB  int               // the VM's disk; 0 = the backend's default
	Nested   bool              // the VM can run its own VMs (/dev/kvm)
	// Balloon: the VM gives the memory it frees back to the host
	// (VMSpec.Balloon) and reclaims its idle cache (vmchamp internal reclaimd).
	Balloon bool
	Network string // NetInternet, NetAll, NetFiltered or NetClosed
	// The vm backend's: the base disk to copy, and the login user, whom
	// the base's vmchamp-boot gives the key.
	Disk VMBaseFiles
	User string
	// DenyLog is where netd logs its refusals, appended (the project's
	// bridge log); "": its own log.
	DenyLog string
	// RulesFile is the network rules file netd reads in network mode
	// filtered (the project's SafeRulesFile), recorded whatever the mode:
	// the mode changes in place.
	RulesFile string
	// UserNS: a container machine allows new user namespaces (a feature
	// of its needs them, guest.Requires.UserNS); else its seccomp
	// profile refuses them (machineSeccomp). UserNSLabel records it.
	UserNS bool
	// NoNewPrivs: a container machine's processes run with
	// no_new_privs (no setuid bit or file capability raises them): sudo
	// is off and no feature needs such a helper (guest.Requires.Setuid).
	NoNewPrivs bool
}

// UserNSLabel ("true", "false") is on a container machine: whether it
// allows new user namespaces (UpOptions.UserNS).
const UserNSLabel = "vmchamp.userns"

// NoNewPrivsLabel ("true", "false") is on a container machine: whether
// its processes run with no_new_privs (UpOptions.NoNewPrivs).
const NoNewPrivsLabel = "vmchamp.no-new-privileges"

// Machine is a machine of a backend, as its VM and listing say.
type Machine struct {
	Name         string            `json:"name"`
	State        string            `json:"state"`
	Image        string            `json:"image"`
	Labels       map[string]string `json:"labels"`
	PortMappings []PortMapping     `json:"port_mappings"`
	// Backend is the backend the machine runs on (BackendVM,
	// BackendContainer), set by whoever listed it.
	Backend string `json:"-"`
	// Engine is the engine a container was listed on (DockerMachines);
	// BackendOf acts on it there.
	Engine Endpoint `json:"-"`
	// Vsock:a vm machine without a NIC (network closed),
	// whose sshd is reached over its vsock device. VsockDown: that
	// device does not run (vmchamp internal vsockd is gone) while it runs: start
	// starts it again (RestartVsockd).
	Vsock, VsockDown bool `json:"-"`
	// NetdDown: a running container on netd's network (network
	// internet, all or filtered) whose netd does not run: it has no network and no ssh
	// port; start starts netd again (RestartContainerNetd).
	NetdDown bool `json:"-"`
	// Net is the guest network netd gives a machine on it (a vm with a
	// NIC, a container on netd), as far as known; else the zero
	// Network.
	Net netd.Network `json:"-"`
}

// PortMapping is a host port that reaches a port of the machine.
type PortMapping struct {
	Guest    int    `json:"guest"`
	Host     int    `json:"host"`
	Protocol string `json:"protocol"`
}

func (m *Machine) Running() bool { return m.State == "running" }

// SSHPort returns the host port mapped to the VM's port 22, 0 if none.
func (m *Machine) SSHPort() int {
	for _, p := range m.PortMappings {
		if p.Guest == 22 && (p.Protocol == "" || p.Protocol == "tcp") {
			return p.Host
		}
	}
	return 0
}

// MachineError is a call of the container engine for a machine that
// failed (not the command it ran: ExecError), as "exec <name> <cmd>".
type MachineError struct {
	Args    []string
	Message string
}

func (e *MachineError) Error() string {
	return fmt.Sprintf("docker %s: %s", strings.Join(e.Args, " "), e.Message)
}

// vmLabels are the labels of a VM made of o (o.Network set): its
// SettingLabels and o.Labels.
func vmLabels(o UpOptions) map[string]string {
	labels := map[string]string{
		SettingLabel("nested"):  strconv.FormatBool(o.Nested),
		SettingLabel("balloon"): strconv.FormatBool(o.Balloon),
		SettingLabel("network"): o.Network,
		// The home is always on the host (a volume): a VM without it is outdated.
		SettingLabel("persist"): "true",
	}
	if o.CPUs > 0 {
		labels[SettingLabel("cpus")] = strconv.Itoa(o.CPUs)
	}
	if o.MemMiB > 0 {
		labels[SettingLabel("memory")] = strconv.Itoa(o.MemMiB)
	}
	if o.DiskGiB > 0 {
		labels[SettingLabel("disk")] = strconv.Itoa(o.DiskGiB)
	}
	for k, v := range o.Labels {
		labels[k] = v
	}
	return labels
}
