package engine

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
)

// On macOS every container engine runs in a VM of its own (Colima,
// OrbStack, Docker Desktop) that shares the user's files, and vm machines
// run on libkrun (hypervisor_darwin.go): the texts and defaults that differ
// there, by hostOS so tests on Linux reach them too.

// OnMac tells whether vmchamp runs on macOS.
func OnMac() bool { return hostOS == "darwin" }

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

// containerAside is a container machine's aside on goos: on a Mac its
// kernel is the one of the engine VM (Colima, OrbStack, Docker Desktop).
func containerAside(goos string) string {
	if goos == "darwin" {
		return "the kernel of the engine VM"
	}
	return "the host's kernel"
}

// EngineName names the engine at ep in a machine row: its Mac app
// ("Docker Desktop"), else its kind ("podman"); "" if unknown.
func EngineName(ep Endpoint) string {
	if p := Product(ep.Host); p != "" {
		return p
	}
	return KindOf(ep)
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
	if KindOf(ep) == KindPodman {
		return "start it: podman machine start"
	}
	return "start it: colima start, orbctl start or open -a Docker"
}

// macPermissionHint: on macOS an engine socket of the user's home is the
// user's own; another one is not for vmchamp.
const macPermissionHint = "that socket is not yours: use an engine of your own (Colima or OrbStack)"

// macApps are the Mac apps that run a docker engine for vmchamp: a
// program of the app in $PATH (prog) or its bundle (app) says it is
// installed.
var macApps = []struct{ name, prog, app string }{
	{"Colima", "colima", ""},
	{"OrbStack", "orbctl", ""},
	{"Docker Desktop", "", "/Applications/Docker.app"},
}

// macAppExists tells whether an app bundle is there; a var for tests.
var macAppExists = fileExists

// macStopped are setup's grey choices for the Mac apps that are installed
// but not running (their socket does not answer, or there is none), also
// when another one runs: one per app, none for an app among usable.
func macStopped(usable []Candidate, fails []probeFail, look func(string) (string, error)) []Candidate {
	var out []Candidate
	for _, a := range macApps {
		if slices.ContainsFunc(usable, func(c Candidate) bool { return productOf(c.Host) == a.name }) {
			continue
		}
		installed := slices.ContainsFunc(fails, func(f probeFail) bool { return productOf(f.ep.Host) == a.name })
		if a.prog != "" {
			if _, err := look(a.prog); err == nil {
				installed = true
			}
		}
		if a.app != "" && macAppExists(a.app) {
			installed = true
		}
		if installed {
			out = append(out, Candidate{Endpoint: Endpoint{Kind: KindDocker}, Missing: "not running", Label: a.name, Hint: a.name + " is not running"})
		}
	}
	return out
}

// macMissing is setup's why and hint when no Mac engine takes container
// machines and no app of macStopped is installed: one that does not
// answer, none.
func macMissing(down *probeFail) (why, hint string) {
	if down != nil {
		return "not running", cmp.Or(productOf(down.ep.Host), "docker") + " is not running"
	}
	return "not installed", "no container engine: install Colima or OrbStack (" + macInstall + "), then run vmchamp setup again"
}

// noMachinesHintFor is NoMachinesHint on goos.
func noMachinesHintFor(goos string) string {
	if goos == "darwin" {
		return "vmchamp self status says what vms lack here; or install Colima or OrbStack (" + macInstall + ")"
	}
	return "install Docker or Podman, or make /dev/kvm usable (VT-x/AMD-V on in the firmware, sudo modprobe kvm_intel or kvm_amd, your user in group kvm)"
}
