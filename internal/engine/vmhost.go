package engine

import (
	"debug/elf"
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// VMHost is what the vm backend needs of the host; Vsock and Ping are optional.
type VMHost struct {
	// QEMU is the qemu-system binary, "" if none.
	QEMU, QEMUVersion string
	// Virtiofsd is the virtiofsd binary, "" if none; its version only if embedded.
	Virtiofsd, VirtiofsdVersion string
	// Vsockd is vhost-device-vsock ($VMCHAMP_VSOCKD or the bundle's, never the host's).
	Vsockd, VsockdVersion, VsockdSource string
	// Krun is vmchamp-krun on macOS, "" if none; it takes the place of all
	// the above.
	Krun string
	// Source is where the tools come from; QEMUData is qemu's -L dir ("" for
	// its own). Bundle paths may not be extracted yet. DataBundled: QEMUData
	// is the bundle's, checked against SHA256SUMS on extraction.
	Source, QEMUData string
	DataBundled      bool
	ToolsErr         error
	// Vsock: network closed needs it. Ping: unprivileged ICMP sockets are
	// allowed. Static: no ELF interpreter, so vmchamp runs in an initrd as is.
	// Accel: the CPU's virtualization is usable (/dev/kvm; macOS: HVF).
	Accel, Vsock, Ping, Static bool
}

// unknownVersion is the embedded QEMU's version without a VERSIONS file.
const unknownVersion = "unknown"

// OK tells whether vm machines run on h: QEMU, virtiofsd and KVM, or
// vmchamp-krun and Hypervisor.framework.
func (h VMHost) OK() bool { return (h.Krun != "" || h.QEMU != "" && h.Virtiofsd != "") && h.Accel }

// CanQEMU tells whether the vm backend runs machines here.
func CanQEMU() bool { return hyper.lack() == "" }

// HasVsock tells whether vm machines get vsock here (needed by network closed).
func HasVsock() bool { return hyper.caps().ClosedNeeds == "" || lookVMTools().vsockd != "" }

// DetectVMHost inspects the host for the vm backend without writing or extracting.
func DetectVMHost() VMHost { return hyper.host() }

func (qemu) host() VMHost {
	t := lookVMTools()
	h := VMHost{
		QEMU:             t.qemu,
		QEMUVersion:      t.qemuVer,
		Virtiofsd:        t.virtiofsd,
		VirtiofsdVersion: t.virtiofsdVer,
		Vsockd:           t.vsockd,
		VsockdVersion:    t.vsockdVer,
		Source:           t.source,
		QEMUData:         t.data,
		DataBundled:      t.bundled,
		Accel:            unix.Access("/dev/kvm", unix.R_OK|unix.W_OK) == nil,
		Vsock:            t.vsockd != "",
		Ping:             pingAllowed(),
		Static:           staticBinary(),
	}
	if t.err != nil && !errors.Is(t.err, errVMToolMissing) {
		h.ToolsErr = t.err
	}
	if h.Vsock {
		h.VsockdSource = SourceEmbedded
		if os.Getenv("VMCHAMP_VSOCKD") != "" {
			h.VsockdSource = SourceEnv
		}
	}
	return h
}

// pingAllowed tells whether the user may open an unprivileged ICMP socket, as
// netd does; on errors other than EACCES/EPERM it reads the range.
func pingAllowed() bool {
	fd, err := pingSocket()
	if err == nil {
		unix.Close(fd)
		return true
	}
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
		return false
	}
	b, err := os.ReadFile("/proc/sys/net/ipv4/ping_group_range")
	if err != nil {
		return false
	}
	gids, _ := unix.Getgroups()
	return pingCovers(string(b), append(gids, os.Getgid()))
}

// pingCovers tells whether a ping_group_range value ("1\t0": none) holds one of gids.
func pingCovers(r string, gids []int) bool {
	f := strings.Fields(r)
	if len(f) != 2 {
		return false
	}
	lo, err1 := strconv.ParseInt(f[0], 10, 64)
	hi, err2 := strconv.ParseInt(f[1], 10, 64)
	if err1 != nil || err2 != nil {
		return false
	}
	for _, g := range gids {
		if int64(g) >= lo && int64(g) <= hi {
			return true
		}
	}
	return false
}

// staticBinary tells whether the running vmchamp has no ELF interpreter.
func staticBinary() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	interp, err := elfInterp(exe)
	return err == nil && !interp
}

// elfInterp tells whether the ELF file path has a PT_INTERP.
func elfInterp(path string) (bool, error) {
	f, err := elf.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return true, nil
		}
	}
	return false, nil
}
