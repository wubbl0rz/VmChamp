package engine

import (
	"debug/elf"
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// VMHost is what the vm backend needs of the host, as DetectVMHost finds
// it. A vm machine runs where OK; Vsock and Ping are optional.
type VMHost struct {
	// QEMU is the qemu-system binary, "" if none; QEMUVersion its
	// version, e.g. "10.0.13", "" if it did not say.
	QEMU, QEMUVersion string
	// Virtiofsd is the virtiofsd binary, "" if none; VirtiofsdVersion
	// its version if known (the embedded bundle's), else "".
	Virtiofsd, VirtiofsdVersion string
	// Vsockd is the vhost-device-vsock binary ($VMCHAMP_VSOCKD, else the
	// bundle's; never the host's), "" if none; VsockdVersion as
	// VirtiofsdVersion; VsockdSource env or embedded.
	Vsockd, VsockdVersion, VsockdSource string
	// Source is where both come from (VMTools: embedded, env);
	// QEMUData qemu's -L dir, "" for its own; ToolsErr why VMTools
	// failed beyond a missing binary. The embedded bundle's paths are
	// where start extracts it, maybe not yet; DataBundled: QEMUData is
	// the bundle's, whose SHA256SUMS the extraction checks.
	Source, QEMUData string
	DataBundled      bool
	ToolsErr         error
	// KVM: /dev/kvm is read- and writable. Vsock: there is a Vsockd
	// (network closed needs it). Ping: ping_group_range
	// covers one of the user's groups (unprivileged ICMP sockets, which
	// ping in machines goes through). Static: vmchamp has no ELF
	// interpreter (it runs inside a machine's initrd as is).
	KVM, Vsock, Ping, Static bool
}

// unknownVersion is the version of the embedded QEMU when its bundle has
// no VERSIONS.
const unknownVersion = "unknown"

// OK tells whether vm machines run on h: QEMU, virtiofsd and /dev/kvm.
func (h VMHost) OK() bool { return h.QEMU != "" && h.Virtiofsd != "" && h.KVM }

// CanQEMU tells whether the vm backend runs machines here (vmReady, and
// the host is OK).
func CanQEMU() bool { return vmReady && DetectVMHost().OK() }

// HasVsock tells whether vm machines get a vsock device here, which
// network closed needs: there is a vhost-device-vsock
// (lookVMTools; nothing is extracted).
func HasVsock() bool { return lookVMTools().vsockd != "" }

// DetectVMHost looks at this host for the vm backend. It writes nothing,
// nor extracts the embedded bundle (lookVMTools).
func DetectVMHost() VMHost {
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
		KVM:              unix.Access("/dev/kvm", unix.R_OK|unix.W_OK) == nil,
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

// pingAllowed tells whether the user may open an unprivileged ICMP socket,
// as netd does: EACCES is ping_group_range not covering the user's groups.
// Other errors fall back to reading the range.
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

// pingCovers tells whether the range of ping_group_range ("0\t2147483647";
// "1\t0" for none) holds one of gids.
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
