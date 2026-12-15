package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// ProjectLabel holds the project directory, so same-named projects keep apart.
const ProjectLabel = "vmchamp.project"

// ProjectRealLabel is the project dir resolved at creation (mounted at
// /work); each start refuses if ProjectLabel now resolves elsewhere. Absent
// on cloned and scratch machines.
const ProjectRealLabel = "vmchamp.project-real"

// ScratchLabel ("true") marks a scratch machine (no project directory).
const ScratchLabel = "vmchamp.scratch"

// SettingLabel records a setting at creation, named and valued like
// settings.Settings.VM (memory in MiB), for later starts to compare.
func SettingLabel(flag string) string { return "vmchamp." + flag }

type UpOptions struct {
	Name string // machine name
	// Hostname is for the container backend; a VM gets it from plan.Setup.
	Hostname string
	Image    string            // Docker: the image in the engine
	Labels   map[string]string // ProjectLabel and whatever else to remember
	Volumes  []string          // host:guest[:ro]
	// Mounts are the volumes of the setting mounts (host:guest[:ro],
	// package mounts): a vm takes other ones at its next start
	// (Sizes.Mounts), a container only as a new machine.
	Mounts  []string
	SSHPort int  // host port on 127.0.0.1 for the VM's port 22
	CPUs    int  // 0 = the backend's default
	MemMiB  int  // 0 = the backend's default
	DiskGiB int  // the VM's disk; 0 = the backend's default
	Nested  bool // the VM can run its own VMs (/dev/kvm)
	// Balloon returns freed guest memory to the host (VMSpec.Balloon, reclaimd).
	Balloon bool
	// USB: the machine takes the setting devices. A vm gets an xHCI
	// (VMSpec.USB), a container the device rule for USB nodes
	// (usbCgroupRule); the bridge plugs the devices in (VMSyncUSB,
	// ContainerSyncUSB). On a rootless engine a container gets
	// USBNodes instead, once: what was plugged in and the user's then.
	USB      bool
	USBNodes []string // host /dev/bus/usb/BBB/DDD
	Network  string   // NetInternet, NetAll, NetFiltered or NetClosed
	// vm backend: the base disk to copy and the login user vmchamp-boot gives the key.
	Disk VMBaseFiles
	User string
	// DenyLog is where netd appends its refusals; "": its own log.
	DenyLog string
	// RulesFile is netd's rules file for mode filtered, recorded in every
	// mode since the mode can change in place.
	RulesFile string
	// UserNS allows new user namespaces in a container (guest.Requires.UserNS);
	// else its seccomp profile refuses them (machineSeccomp).
	UserNS bool
	// NoNewPrivs sets no_new_privs in a container, so no setuid bit or file
	// capability raises privileges; only when sudo is off and no feature
	// needs one (guest.Requires.Setuid).
	NoNewPrivs bool
}

// allVolumes are o's volumes and its mounts'.
func (o UpOptions) allVolumes() []string {
	return append(append([]string(nil), o.Volumes...), o.Mounts...)
}

// UserNSLabel records UpOptions.UserNS on a container machine.
const UserNSLabel = "vmchamp.userns"

// NoNewPrivsLabel records UpOptions.NoNewPrivs on a container machine.
const NoNewPrivsLabel = "vmchamp.no-new-privileges"

// Machine is a machine as its backend reports it.
type Machine struct {
	Name         string            `json:"name"`
	State        string            `json:"state"`
	Image        string            `json:"image"`
	Labels       map[string]string `json:"labels"`
	PortMappings []PortMapping     `json:"port_mappings"`
	// Backend (BackendVM, BackendContainer) is set by whoever listed it.
	Backend string `json:"-"`
	// Engine is the engine a container was listed on; BackendOf acts there.
	Engine Endpoint `json:"-"`
	// Vsock: a vm without NIC (network closed), ssh over vsock. VsockDown:
	// it runs but vsockd is gone; start restarts it (RestartVsockd).
	Vsock, VsockDown bool `json:"-"`
	// NetdDown: a running container's netd is gone, so no network and no ssh
	// port; start restarts it (RestartContainerNetd).
	NetdDown bool `json:"-"`
	// Net is the guest network netd gives the machine, if known.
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

// MachineError is a failed engine call for a machine (the command's own failure is ExecError).
type MachineError struct {
	Args    []string
	Message string
}

func (e *MachineError) Error() string {
	return fmt.Sprintf("docker %s: %s", strings.Join(e.Args, " "), e.Message)
}

// vmLabels are o's SettingLabels plus o.Labels.
func vmLabels(o UpOptions) map[string]string {
	labels := map[string]string{
		SettingLabel("nested"):  strconv.FormatBool(o.Nested),
		SettingLabel("balloon"): strconv.FormatBool(o.Balloon),
		SettingLabel("network"): o.Network,
		// The home is always on the host; a VM without this label is outdated.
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
	MarkSetup(labels)
	return labels
}
