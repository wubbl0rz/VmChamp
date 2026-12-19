package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// arm64 vm machines on an amd64 Linux host (the setting arch, experimental):
// QEMU's TCG emulates the whole machine, so the host changes nothing (no
// binfmt_misc, no packages). What it takes, all inside this vmchamp (build
// tag arm64tcg, build.sh with VMCHAMP_ARM64=1):
//
//   - the emulator bundle vmassets-tcg-arm64.tar.xz (tools/qemu-static,
//     tcg-arm64): qemu-system-aarch64 with TCG for the machine, and
//     qemu-aarch64 (user mode) for the RUN steps of its base's build,
//     which run in the builder vm with a binfmt_misc handler there
//     (QBuilder.Emulate), never on the host;
//   - a linux/arm64 vmchamp for the guest tools (guestbinary_embed_tcg.go).
//
// virtiofsd and vhost-device-vsock run on the host: the main bundle's.
// For developers, VMCHAMP_QEMU_ARM64, VMCHAMP_QEMU_USER_ARM64 and
// VMCHAMP_GUEST_BIN_ARM64 name their own instead.

// tcgAssets is the embedded vmassets-tcg-arm64.tar.xz; nil when built
// without the tag arm64tcg.
var tcgAssets []byte

// The emulator bundle's binaries.
const (
	tcgQemuBin = "qemu-system-aarch64"
	tcgUserBin = "qemu-aarch64"
)

// ArchLabel records an emulated machine's GOARCH (UpOptions.Arch); a
// machine without it has the host's.
const ArchLabel = "vmchamp.arch"

// MachineArchOf is m's GOARCH: its ArchLabel, else the host's.
func MachineArchOf(m *Machine) string { return MachineArch(m.Labels[ArchLabel]) }

// Emulated tells whether a machine of the GOARCH arch ("" the host's) is
// emulated here.
func Emulated(arch string) bool { return arch != "" && arch != runtime.GOARCH }

// MachineArch is arch, or the host's for "".
func MachineArch(arch string) string {
	if arch == "" {
		return runtime.GOARCH
	}
	return arch
}

// emulatedHost: the host emulates arm64 vms (amd64 Linux); a var for tests.
var emulatedHost = runtime.GOOS == "linux" && runtime.GOARCH == "amd64"

// emulatorTools are the emulator's binaries, as emulatorToolsFor finds them.
type emulatorTools struct {
	qemu, user string // qemu-system-aarch64, qemu-aarch64
	source     string // SourceEmbedded or SourceEnv
	version    string // the bundle's qemu, "" from env
	err        error
}

// emulatorToolsFor are the emulator's binaries: env first, else the
// bundle, extracted unless look (status, setup: nothing written).
func emulatorToolsFor(getenv func(string) string, look bool) emulatorTools {
	eq, eu := getenv("VMCHAMP_QEMU_ARM64"), getenv("VMCHAMP_QEMU_USER_ARM64")
	if eq != "" && eu != "" {
		return emulatorTools{qemu: eq, user: eu, source: SourceEnv}
	}
	var t emulatorTools
	switch {
	case tcgAssets == nil:
		t = emulatorTools{err: fmt.Errorf("this vmchamp has no emulator for arm64 built in (build.sh with VMCHAMP_ARM64=1): %w", errVMToolMissing)}
	case look:
		t = lookTCG()
	default:
		t = extractTCG()
	}
	if eq != "" || eu != "" {
		t.source = SourceEnv
		if eq != "" {
			t.qemu, t.version = eq, ""
		}
		if eu != "" {
			t.user = eu
		}
		if t.qemu != "" && t.user != "" {
			t.err = nil
		}
	}
	return t
}

var extractTCG = sync.OnceValue(func() emulatorTools {
	base, err := vmAssetsBase()
	if err != nil {
		return emulatorTools{err: err}
	}
	// The lock is held until exit, as embeddedTools'.
	dir, _, err := useVMAssets(base, tcgAssets)
	if err != nil {
		return emulatorTools{source: SourceEmbedded, err: fmt.Errorf("the arm64 emulator: %w", err)}
	}
	return tcgToolsIn(dir, filepath.Join(dir, "VERSIONS"))
})

func lookTCG() emulatorTools {
	base, err := vmAssetsBase()
	if err != nil {
		return emulatorTools{err: err}
	}
	dir := bundleDir(base, tcgAssets)
	return tcgToolsIn(dir, filepath.Join(dir, "VERSIONS"))
}

func tcgToolsIn(dir, versions string) emulatorTools {
	v := readVersions(versions, tcgAssets).qemu
	return emulatorTools{
		qemu: filepath.Join(dir, tcgQemuBin), user: filepath.Join(dir, tcgUserBin),
		source: SourceEmbedded, version: v,
	}
}

// emulatedGuestBin is VMCHAMP_GUEST_BIN_<ARCH>, a static vmchamp for the
// emulated arch, "" if unset.
func emulatedGuestBin(arch string) string {
	return os.Getenv("VMCHAMP_GUEST_BIN_" + strings.ToUpper(arch))
}

// EmulatedVMReason is why no vm of the GOARCH arch runs here, "" if one
// does (the host's own arch always does, as far as the arch goes). It
// extracts nothing.
func EmulatedVMReason(arch string) string {
	if !Emulated(arch) {
		return ""
	}
	if !emulatedHost || arch != "arm64" {
		return fmt.Sprintf("a %s machine on a %s/%s host is not emulated (only arm64 vms on amd64 Linux)", arch, runtime.GOOS, runtime.GOARCH)
	}
	if t := emulatorToolsFor(os.Getenv, true); t.err != nil {
		return t.err.Error()
	}
	if emulatedGuestBin(arch) == "" && guestBinaries[arch] == nil {
		return errNoGuestBinary(arch).Error()
	}
	return ""
}

// EmulatorBrief is what this vmchamp emulates and with what, for self
// status ("arm64 · qemu 11.1.4 · embedded"), "" if it emulates nothing.
// It extracts nothing.
func EmulatorBrief() string {
	if !emulatedHost || EmulatedVMReason("arm64") != "" {
		return ""
	}
	t := emulatorToolsFor(os.Getenv, true)
	q := "qemu"
	if t.version != "" {
		q += " " + t.version
	}
	return "arm64 · " + q + " tcg · " + t.source
}

// emulatedArgs are the first qemu args of an emulated arm64 vm, in place
// of q35, KVM and the host's CPU: the virt board with a GICv3 and PCIe
// (the same virtio-pci devices as on q35), TCG with a thread per vCPU and
// a 256 MiB translation cache, the newest CPU QEMU emulates with the
// cheapest pointer authentication.
func emulatedArgs(s VMSpec) []string {
	return []string{
		"-name", qemuOpt(s.Name),
		"-nodefaults", "-no-user-config",
		"-machine", "virt,gic-version=3,memory-backend=mem",
		"-accel", "tcg,thread=multi,tb-size=256",
		"-cpu", "max,pauth-impdef=on",
	}
}
