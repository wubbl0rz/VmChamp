package engine

import (
	"path/filepath"
	"strings"
)

// On macOS every container engine runs in a VM of its own (Colima,
// OrbStack, Docker Desktop) that shares the user's files, and vm machines
// come later: the texts and defaults that differ there, by hostOS so tests
// on Linux reach them too.

// OnMac tells whether vmchamp runs on macOS.
func OnMac() bool { return hostOS == "darwin" }

// VMBackendHere tells whether this OS has the vm backend at all (macOS:
// not yet), so whether its builder and base disks are worth a word.
func VMBackendHere() bool { return !OnMac() }

// RootIsHostRoot tells whether root in a container machine on a rootful
// engine is root on the host's files (rootIsHostRoot).
func RootIsHostRoot() bool { return rootIsHostRoot(hostOS) }

// linuxSockets are tried in order when nothing is configured: Docker
// (rootful, Desktop, rootless), then Podman (rootless, rootful).
var linuxSockets = []string{
	"/var/run/docker.sock",
	"~/.docker/run/docker.sock",
	"$XDG_RUNTIME_DIR/docker.sock",
	"$XDG_RUNTIME_DIR/podman/podman.sock",
	"/run/podman/podman.sock",
}

// macSockets: Colima's default profile, OrbStack, Docker Desktop, and
// /var/run/docker.sock (a link Docker Desktop or OrbStack may make).
var macSockets = []string{
	"~/.colima/default/docker.sock",
	"~/.orbstack/run/docker.sock",
	"~/.docker/run/docker.sock",
	"/var/run/docker.sock",
}

// socketsFor are the default sockets on goos.
func socketsFor(goos string) []string {
	if goos == "darwin" {
		return macSockets
	}
	return linuxSockets
}

// noEngineText is ErrNoEngine's text on goos.
func noEngineText(goos string) string {
	if goos == "darwin" {
		return "no container engine found: install Colima or OrbStack (" + macInstall + "), or point DOCKER_HOST at one"
	}
	return "no container engine found: install Docker (or run Podman's `podman system service`), or point DOCKER_HOST at one"
}

// macInstall installs the free engine vmchamp names first on macOS.
const macInstall = "brew install colima docker, then colima start"

// Product names the Mac app behind an engine socket ("Colima",
// "OrbStack", "Docker Desktop"), "" if unknown or not on macOS.
func Product(host string) string {
	if !OnMac() {
		return ""
	}
	return productOf(host)
}

// productOf is Product on any OS, by the socket path.
func productOf(host string) string {
	p := filepath.ToSlash(strings.TrimPrefix(host, "unix://"))
	switch {
	case strings.Contains(p, "/.colima/"):
		return "Colima"
	case strings.Contains(p, "/.orbstack/"):
		return "OrbStack"
	case strings.Contains(p, "/.docker/run/"):
		return "Docker Desktop"
	}
	return ""
}

// colimaProfile is the Colima profile of a socket path, "" for default.
func colimaProfile(host string) string {
	p := filepath.ToSlash(strings.TrimPrefix(host, "unix://"))
	_, rest, ok := strings.Cut(p, "/.colima/")
	if !ok {
		return ""
	}
	prof, _, _ := strings.Cut(rest, "/")
	if prof == "default" {
		return ""
	}
	return prof
}

// macStartHint is how to start the Mac engine at ep that does not answer.
func macStartHint(ep Endpoint) string {
	switch productOf(ep.Host) {
	case "Colima":
		if p := colimaProfile(ep.Host); p != "" {
			return "start it: colima start -p " + p
		}
		return "start it: colima start"
	case "OrbStack":
		return "start it: orbctl start"
	case "Docker Desktop":
		return "start it: open -a Docker"
	}
	return "start it"
}

// macPermissionHint: on macOS an engine socket of the user's home is the
// user's own; another one is not for vmchamp.
const macPermissionHint = "that socket is not yours: use an engine of your own (Colima or OrbStack)"

// macMissing is setup's why and hint when no Mac engine takes container
// machines: one that does not answer, an app that is not running, none.
func macMissing(down *probeFail, look func(string) (string, error)) (why, hint string) {
	if down != nil {
		return "not running", "docker does not answer at " + strings.TrimPrefix(down.ep.Host, "unix://") + ": " + macStartHint(down.ep)
	}
	for _, a := range []struct{ prog, name, start string }{
		{"colima", "Colima", "colima start"},
		{"orbctl", "OrbStack", "orbctl start"},
	} {
		if _, err := look(a.prog); err == nil {
			return "not running", a.name + " is installed, but not running: start it with " + a.start
		}
	}
	return "not installed", "no container engine: install Colima or OrbStack (" + macInstall + "), then run vmchamp setup again"
}

// noMachinesHintFor is NoMachinesHint on goos.
func noMachinesHintFor(goos string) string {
	if goos == "darwin" {
		return "install Colima or OrbStack (" + macInstall + ")"
	}
	return "install Docker or Podman, or make /dev/kvm usable (VT-x/AMD-V on in the firmware, sudo modprobe kvm_intel or kvm_amd, your user in group kvm)"
}

// macNoVMs is NoVMsReason on macOS.
const macNoVMs = "macOS gets vm machines in a later vmchamp, containers only so far"
