package settings

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// Host is what vmchamp setup proposes from the host: its CPUs and memory,
// and what the machine can take over.
type Host struct {
	CPUs              int
	MemMiB            int // 0: unknown
	GitName, GitEmail string
	Timezone          string
	Locale            string
	// VMs: the vm backend runs here (engine.CanQEMU). Vsock: there is a
	// vhost-device-vsock (engine.HasVsock), which a vm's network closed needs.
	VMs, Vsock bool
	// NoVMs is what the host lacks for VMs (engine.NoVMsReason), e.g. "no
	// /dev/kvm"; set only without VMs.
	NoVMs string
	// NoEmulation is why no machine of another arch runs here (arch.go),
	// "" if one does.
	NoEmulation string
	// NoGPU is what the host lacks for gpu native (noGPU), "" if nothing.
	NoGPU string
	// Engine: the host has a container engine (engine.HasEngine), for
	// containers and to build images in.
	Engine bool
	// EngineCaps: whether the engine is Podman, rootless
	// (engine.EngineCapsOf); zero, taken as rootful Docker, when unknown.
	// Set by SetEngineCaps, not DetectHost.
	EngineCaps engine.EngineCaps
	// Engines are setup's engine choices (engine.EngineChoices): the
	// usable engines that answer here, a kind without one as Missing. Set
	// by setup, not DetectHost.
	Engines []engine.Candidate
	// Git: the project's directory is a git repo, which Settings.Clone
	// needs. Set by the caller, not DetectHost.
	Git bool
	// Running: the project's machine runs, so the form offers the modes
	// until stop (UntilStopModes). Set by the caller, not DetectHost.
	Running bool
	// Features are those setup offers (FeatureChoices).
	Features []FeatureChoice
	// USB are the host's USB devices (usb.Scan), USBUsable those this
	// user may open, by port.
	USB       []usb.Device
	USBUsable map[string]bool
	// LoginWarns are the tools of AuthTools without a login on the host,
	// each with its warning: "claude: no login yet: vmchamp auth
	// claude login", "ssh: no ssh agent on the host (SSH_AUTH_SOCK)". Set
	// by the caller, not DetectHost.
	LoginWarns map[string]string
}

// SetEngineCaps asks this run's engine what it is (EngineCaps), if h has
// one: for NestedContainersMisfit and SudoHelp's rootful-engine warning.
func (h *Host) SetEngineCaps(ctx context.Context) {
	if h.Engine {
		h.EngineCaps = engine.EngineCapsOf(ctx)
	}
}

// onEngineOf is h with the EngineCaps of the engine s records, if it is
// one of h.Engines (the engine row picks among those); else h as it is
// (the run's engine).
func (h Host) onEngineOf(s *Settings) Host {
	if i := h.engineIndex(s.EngineHost); i >= 0 {
		h.EngineCaps = h.Engines[i].Caps()
	}
	return h
}

// engineIndex is the index of the engine at host in h.Engines, -1 if
// none is.
func (h Host) engineIndex(host string) int {
	if host == "" {
		return -1
	}
	return slices.IndexFunc(h.Engines, func(c engine.Candidate) bool { return engine.SameHost(c.Host, host) })
}

// NoMachines tells whether no machine can run on h: no VMs, no engine.
func (h Host) NoMachines() bool { return !h.VMs && !h.Engine }

// Backends are the backends setup offers on h, of engine.Backends: one
// of VMs (vm) where they run, a container's (docker) always.
func (h Host) Backends() []string {
	var bs []string
	for _, b := range engine.Backends {
		if engine.CapsOf(b).Kind == engine.KindVM && !h.VMs {
			continue
		}
		bs = append(bs, b)
	}
	return bs
}

// DetectHost looks at this machine. What it cannot find stays zero.
func DetectHost() Host {
	h := Host{CPUs: runtime.NumCPU(), MemMiB: int(runcfg.HostMemory() >> 20), Timezone: hostTimezone(), Locale: hostLocale()}
	h.VMs, h.Vsock, h.Engine = engine.CanQEMU(), engine.HasVsock(), engine.HasEngine()
	if !h.VMs {
		h.NoVMs = engine.NoVMsReason()
	}
	h.NoEmulation = noEmulation()
	h.NoGPU = noGPU()
	h.GitName = gitConfig("user.name")
	h.GitEmail = gitConfig("user.email")
	h.Features, _ = FeatureChoices()
	h.detectUSB()
	return h
}

// FeatureChoice is a feature setup offers: a built-in one or the user's
// own (project.FeaturesDir).
type FeatureChoice struct {
	Name, Summary string
	User          bool
	// Groups are the groups it puts the user in: with sudo no it cannot
	// be on (NoSudoConflict).
	Groups []string
	// Gone: not there any more, only named by the settings (a feature
	// of the user's removed since); setup's form offers it to take out.
	Gone bool
	// Requires is where it fits (FeatureMisfit), nil: everywhere.
	Requires *guest.Requires
}

// FeatureChoices are the features there are, by name: the built-in ones
// and the user's that read (a broken one is in the error, not in the
// list).
func FeatureChoices() ([]FeatureChoice, error) {
	b, err := guest.Builtin()
	if err != nil {
		return nil, err
	}
	dir, err := project.FeaturesDir()
	if err != nil {
		return nil, err
	}
	u, err := guest.LoadUserFeatures(dir, b)
	var cs []FeatureChoice
	for _, f := range guest.CatalogWith(b, u) {
		cs = append(cs, FeatureChoice{Name: f.Name, Summary: f.Summary, User: f.User, Groups: f.Groups, Requires: f.Requires})
	}
	slices.SortFunc(cs, func(a, b FeatureChoice) int { return strings.Compare(a.Name, b.Name) })
	return cs, err
}

// Preset is a size of the machine setup offers.
type Preset struct {
	Name   string
	CPUs   int
	MemMiB int
}

// defaultPreset is the preset setup proposes the first time, if the host
// has room for it.
const defaultPreset = "medium"

// DefaultDiskGiB is the disk size setup proposes, and Parse's when disk is
// unset.
const DefaultDiskGiB = 100

// Presets are the sizes setup offers on h: those that fit in max, then max
// itself: all CPUs but one and 2/3 of the memory (rounded down to 512 MiB),
// unless a smaller one is the same.
func Presets(h Host) []Preset {
	top := maxPreset(h)
	var ps []Preset
	for _, p := range []Preset{{"small", 2, 4096}, {"medium", 4, 8192}, {"large", 8, 16384}} {
		if p.CPUs <= top.CPUs && p.MemMiB <= top.MemMiB {
			ps = append(ps, p)
		}
	}
	if n := len(ps); n == 0 || ps[n-1].CPUs != top.CPUs || ps[n-1].MemMiB != top.MemMiB {
		ps = append(ps, top)
	}
	return ps
}

// maxPreset is the most setup offers on h; 4g of memory when the host's is
// not known.
func maxPreset(h Host) Preset {
	p := Preset{Name: "max", CPUs: max(h.CPUs-1, 1), MemMiB: 4096}
	if h.MemMiB > 0 {
		p.MemMiB = min(max(h.MemMiB*2/3/512*512, 512), MemCap(h))
	}
	return p
}

// minMemMiB is the least memory a machine may have.
const minMemMiB = 256

// hostReserveMiB is what of the host's memory a machine never gets.
const hostReserveMiB = 2048

// MemCap is the most memory a machine may have on h: all but
// hostReserveMiB, down to whole GiB (at least 256 MiB); 0 if the host's
// memory is not known.
func MemCap(h Host) int {
	if h.MemMiB <= 0 {
		return 0
	}
	return max((h.MemMiB-hostReserveMiB)/1024*1024, minMemMiB)
}

// MaxDiskGiB is the largest disk a machine may have: a disk only grows, so
// a typo would stay for good. Fixed rather than free space: the disk is a
// sparse file, and free space comes and goes.
const MaxDiskGiB = 2048

// Fit brings what of s is out of range on h within it: cpus to h's CPUs,
// memory to minMemMiB through MemCap, the disk to minDiskGiB through
// MaxDiskGiB; a limit h does not know (0) stays out. It says each change,
// e.g. "cpus 64 → 16 (the host has 16)". For settings from a bigger host or
// edited by hand; the file stays as it is until setup saves it. Only the
// sizes s's backend takes.
func (s *Settings) Fit(h Host) []string {
	sz := s.Sizes()
	var notes []string
	if sz.Has(engine.SizeCPUs) && h.CPUs > 0 && s.CPUs > h.CPUs {
		notes = append(notes, fmt.Sprintf("cpus %d → %d (the host has %d)", s.CPUs, h.CPUs, h.CPUs))
		s.CPUs = h.CPUs
	}
	switch c := MemCap(h); {
	case !sz.Has(engine.SizeMemory):
	case c > 0 && s.MemMiB > c:
		notes = append(notes, fmt.Sprintf("memory %s → %s (at most: %s stay free for the host)", FormatMem(s.MemMiB), FormatMem(c), FormatMem(hostReserveMiB)))
		s.MemMiB = c
	case s.MemMiB > 0 && s.MemMiB < minMemMiB:
		notes = append(notes, fmt.Sprintf("memory %s → %s (at least)", FormatMem(s.MemMiB), FormatMem(minMemMiB)))
		s.MemMiB = minMemMiB
	}
	switch {
	case !sz.Has(engine.SizeDisk):
	case s.DiskGiB > MaxDiskGiB:
		notes = append(notes, fmt.Sprintf("disk %d → %d GiB (at most)", s.DiskGiB, MaxDiskGiB))
		s.DiskGiB = MaxDiskGiB
	case s.DiskGiB > 0 && s.DiskGiB < minDiskGiB:
		notes = append(notes, fmt.Sprintf("disk %d → %d GiB (at least)", s.DiskGiB, minDiskGiB))
		s.DiskGiB = minDiskGiB
	}
	return notes
}

// DefaultBackend is the backend setup proposes on h: vm where it runs
// (h.VMs), else docker, which it names even when there is no engine
// (NoMachines).
func DefaultBackend(h Host) string { return h.Backends()[0] }

// Defaults are the settings setup proposes the first time: the backend
// DefaultBackend, the size defaultPreset, or the largest preset when it
// does not fit, the backend's default network, the host's git identity,
// timezone and locale, and nothing else.
func Defaults(h Host) Settings {
	ps := Presets(h)
	size := ps[len(ps)-1]
	for _, p := range ps {
		if p.Name == defaultPreset {
			size = p
		}
	}
	s := Settings{Distro: plan.Distros[0].Name, Backend: DefaultBackend(h), Network: engine.DefaultNetwork(DefaultBackend(h)), CPUs: size.CPUs, MemMiB: size.MemMiB, DiskGiB: DefaultDiskGiB, Balloon: true}
	if h.GitName != "" && h.GitEmail != "" {
		s.GitName, s.GitEmail = h.GitName, h.GitEmail
	}
	s.TakeHost(h)
	return s
}

// hostTimezone is $TZ, else where /etc/localtime points into a zoneinfo
// directory, else /etc/timezone.
func hostTimezone() string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" && !filepath.IsAbs(tz) {
		return tz
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(target, "zoneinfo/"); ok && zone != "" {
			return zone
		}
	}
	if b, err := os.ReadFile("/etc/timezone"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

// hostLocale is the locale of $LC_ALL or $LANG as NormalizeLocale makes it.
func hostLocale() string {
	for _, env := range []string{"LC_ALL", "LANG"} {
		if v := os.Getenv(env); v != "" {
			return NormalizeLocale(v)
		}
	}
	return ""
}

// NormalizeLocale turns a locale name into the form Debian's locale.gen
// lists, for UTF-8 only: "de_DE.utf8" is "de_DE.UTF-8", "C" and "POSIX"
// are "C.UTF-8", another charset is "" (not taken over).
func NormalizeLocale(v string) string {
	v, mod, _ := strings.Cut(v, "@")
	name, charset, _ := strings.Cut(v, ".")
	if name == "C" || name == "POSIX" {
		return "C.UTF-8"
	}
	if c := strings.ToLower(strings.ReplaceAll(charset, "-", "")); c != "utf8" || name == "" {
		return ""
	}
	l := name + ".UTF-8"
	if mod != "" {
		l += "@" + mod
	}
	return l
}

func gitConfig(key string) string {
	out, err := hostgit.Command(context.Background(), "", "config", "--global", "--get", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
