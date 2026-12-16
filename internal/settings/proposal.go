package settings

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// custom is the size row's value for CPUs and memory of no preset.
const custom = "custom"

// Proposal is what the setup form starts from: cur, with a
// Linux this host can run, the git identity fresh from h (if cur has
// one) and the sizes within h's (Fit).
func Proposal(cur Settings, h Host) Settings {
	s := cur
	s.Distro = defaultDistro(cur).Name
	s.GitName, s.GitEmail = "", ""
	if h.GitName != "" && h.GitEmail != "" && cur.GitName != "" {
		s.GitName, s.GitEmail = h.GitName, h.GitEmail
	}
	if !slices.Contains(h.Backends(), s.Backend) {
		// Saved for a backend that does not run here.
		s.Backend = DefaultBackend(h)
	}
	s.fixNetwork(h.Vsock)
	if s.CPUs == 0 || s.MemMiB == 0 {
		// Saved for a container, which has no size: the default one, should
		// the backend become vm.
		d := Defaults(h)
		s.CPUs, s.MemMiB = d.CPUs, d.MemMiB
	}
	if s.DiskGiB == 0 {
		s.DiskGiB = DefaultDiskGiB // nor a disk
	}
	if !h.Git {
		s.Clone = false // locked: off
	}
	s.Fit(h) // saved on a bigger host, or edited by hand
	s.TakeHost(h)
	return s
}

// parseNetwork reads the name of one of backend's networks
// (Caps.Networks, vsock).
func parseNetwork(backend string, vsock bool, a string) (string, error) {
	a = strings.ToLower(strings.TrimSpace(a))
	ns := engine.CapsOf(backend).Networks(vsock)
	switch {
	case slices.Contains(ns, a):
		return a, nil
	case engine.IsolatedNetwork(a) && engine.ClosedNeeds(backend, vsock) != "":
		return "", fmt.Errorf("%s: %s", engine.ClosedNeeds(backend, vsock), strings.Join(ns, ", "))
	}
	return "", fmt.Errorf("%q is not a network: %s", a, strings.Join(ns, ", "))
}

// UntilStopSuffix makes a network value for the running machine only,
// until it stops: internet-until-stop (Settings.NetworkUntilStop).
const UntilStopSuffix = "-until-stop"

// UntilStopModes are the modes a running machine can have until it stops.
var UntilStopModes = []string{engine.NetInternet, engine.NetAll}

// ParseUntilStop: "internet-until-stop" is internet, true; any other
// value false.
func ParseUntilStop(v string) (string, bool) {
	mode, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(v)), UntilStopSuffix)
	return mode, ok && slices.Contains(UntilStopModes, mode)
}

// untilStopOffered: a machine running in mode saved can switch until it
// stops; never out of closed (engine.LiveNetwork).
func untilStopOffered(h Host, saved string) bool {
	return h.Running && !engine.IsolatedNetwork(saved)
}

// untilStopValues are the network values of UntilStopModes in ns.
func untilStopValues(ns []string) []string {
	var vs []string
	for _, m := range UntilStopModes {
		if slices.Contains(ns, m) {
			vs = append(vs, m+UntilStopSuffix)
		}
	}
	return vs
}

// fixNetwork makes s's Network one its Backend offers (with vsock or
// not): none, or closed for a vm without vsock, becomes the
// backend's default.
func (s *Settings) fixNetwork(vsock bool) {
	ns := engine.CapsOf(s.Backend).Networks(vsock)
	if !slices.Contains(ns, s.Network) {
		s.Network = engine.DefaultNetwork(s.Backend)
	}
	if !slices.Contains(ns, s.NetworkUntilStop) {
		s.NetworkUntilStop = ""
	}
}

// parseBackend reads the name of one of h.Backends.
func parseBackend(h Host, a string) (string, error) {
	a = strings.ToLower(strings.TrimSpace(a))
	bs := h.Backends()
	switch {
	case slices.Contains(bs, a):
		return a, nil
	case slices.Contains(engine.Backends, a) && engine.OnMac() && h.NoVMs != "":
		return "", fmt.Errorf("%s is not available on this host: %s", a, h.NoVMs)
	case slices.Contains(engine.Backends, a):
		return "", fmt.Errorf("%s is not available on this host: %s", a, strings.Join(bs, " or "))
	}
	return "", fmt.Errorf("%q is not a backend: %s", a, strings.Join(bs, " or "))
}

// minDiskGiB: the disk holds the image (a dev image is a few GiB) and
// all that is installed on top; less would soon be full.
const minDiskGiB = 10

// supportedDistros are the plan.Distros this host can run, moreDistros
// the plan.MoreDistros.
func supportedDistros() []*plan.Distro { return supported(plan.Distros) }
func moreDistros() []*plan.Distro      { return supported(plan.MoreDistros) }

func supported(all []*plan.Distro) []*plan.Distro {
	var ds []*plan.Distro
	for _, d := range all {
		if d.Supported() {
			ds = append(ds, d)
		}
	}
	return ds
}

// distroNamed is the Linux this host can run named a, of either list.
func distroNamed(a string) (*plan.Distro, error) { return distroNamedOn(a, runtime.GOARCH) }

// distroNamedOn is distroNamed on a host of the GOARCH arch.
func distroNamedOn(a, arch string) (*plan.Distro, error) {
	d := plan.DistroByName(a)
	switch {
	case d != nil && d.SupportedOn(arch):
		return d, nil
	case d != nil:
		return nil, fmt.Errorf("%s has no image for %s (only %s); the Linuxes here are", d.Name, arch, strings.Join(d.Arches, ", "))
	}
	return nil, fmt.Errorf("%q is not one of the Linuxes", a)
}

// defaultDistro is cur's Linux if this host can run it, else the first.
func defaultDistro(cur Settings) *plan.Distro {
	if d := cur.Linux(); d.Supported() {
		return d
	}
	return supportedDistros()[0]
}

func hostMem(h Host) string {
	if h.MemMiB > 0 {
		return ui.Bytes(int64(h.MemMiB) << 20)
	}
	return "?"
}

// FormatMem shows MiB exactly, as runcfg.ParseMemory reads it back: "8 GiB",
// "9.5 GiB", else "1000 MiB".
func FormatMem(mib int) string {
	if mib%512 == 0 && mib >= 1024 {
		return strconv.FormatFloat(float64(mib)/1024, 'f', -1, 64) + " GiB"
	}
	return strconv.Itoa(mib) + " MiB"
}
