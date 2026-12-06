package engine

import (
	"bufio"
	"cmp"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// qemuBin is the exe name of the qemu a vm machine runs (VMTools).
const qemuBin = "qemu-system-x86_64"

// Files in a machine's runtime dir.
const (
	qemuPidFile = "qemu.pid"
	qmpSockFile = "qmp.sock"
	qemuErrFile = "qemu.err"
	// statsQMPFile is a second QMP socket, for the stats (vmGuestMem):
	// QMP serves one client at a time, and the first is Stop's.
	statsQMPFile = "qmp-stats.sock"
)

// balloonStatsSecs is how often the guest updates the balloon's stats.
const balloonStatsSecs = 5

// VMSpec is one boot of a vm machine.
type VMSpec struct {
	Name                    string
	CPUs, MemMiB            int
	Nested                  bool // keep vmx/svm for the guest
	Kernel, Initrd, Cmdline string
	Disks                   []VMDisk // the first is /dev/vda
	NetSocket               string   // the forwarder's stream socket; "" = no NIC
	Shares                  []VMShare
	Vsock                   bool   // a vsock device (vhost-device-vsock, see vsock.go)
	RuntimeDir              string // pids and sockets (vmRuntimeDir)
	ConsoleLog              string // the serial console
	// ConsoleCap: the console goes to ConsoleLog through vmchamp internal consoled,
	// which caps it (console.go); else qemu writes ConsoleLog, unbounded.
	ConsoleCap bool
	// Balloon: a virtio-balloon with free page reporting, so the guest
	// gives the pages it frees back to the host (QEMU punches them out of
	// the memfd), and its stats every balloonStatsSecs (StatsQMP);
	// deflate-on-oom: an inflated balloon gives way to the guest before
	// its OOM killer.
	Balloon bool
}

// VMDisk is a raw disk image. Serial is its virtio serial: the guest's
// /sys/block/vdX/serial and /dev/disk/by-id/virtio-<Serial>.
type VMDisk struct {
	Path     string
	Format   string // FormatRaw ("") or FormatQcow2 (its backing files read-only)
	ReadOnly bool
	Serial   string // the guest's /dev/disk/by-id/virtio-<Serial>; "" none
	// NoFlush: QEMU ignores the guest's flushes (cache=unsafe), for a
	// disk that is thrown away unless its VM powers off cleanly (a
	// layer's): what it wrote reaches the file when QEMU closes it, the
	// caller syncs the file then.
	NoFlush bool
}

// VMShare is a virtiofs share: Dir on the host, mounted in the guest by
// Tag. Socket is virtiofsd's; "" = <RuntimeDir>/fs-<Tag>.sock. ReadOnly:
// virtiofsd refuses every write, whatever the guest mounts.
type VMShare struct {
	Tag, Socket string
	Dir         string
	ReadOnly    bool
	// Pin: Dir is a recorded real path (no symlink in it), opened
	// without following one, and virtiofsd must be serving that very
	// dir (startVirtiofsd): a machine's mounts.
	Pin bool
}

// shareSocket is the virtiofsd socket of share sh.
func (s VMSpec) shareSocket(sh VMShare) string {
	if sh.Socket != "" {
		return sh.Socket
	}
	return s.RuntimeDir + "/fs-" + sh.Tag + ".sock"
}

// q35Off turns off what q35 has built in and no guest of ours uses, so a
// guest cannot reach it: the AHCI (SATA) controller, the SMBus, the PS/2
// controller (i8042), SMM, the VMware port and the i8254 PIT (KVM's
// in-kernel one: the guests' kernels keep time by kvmclock and the local
// APIC's timer). The console is the serial port, disks and NIC are
// virtio.
const q35Off = "sata=off,smbus=off,i8042=off,smm=off,vmport=off,pit=off"

// virtioModern goes on every virtio-pci device that has the property:
// modern virtio (1.0) only, no legacy I/O-port transport and its request
// parsing (security audit, "Surface we could disable"). vhost-user-fs-pci
// is modern only already (it has no such property).
const virtioModern = ",disable-legacy=on"

// netCtrlOff turns off virtio-net control-queue commands no guest of ours
// needs: VLAN filtering and the extra receive modes (netd has no VLANs
// and filters no MACs).
const netCtrlOff = ",ctrl_vlan=off,ctrl_rx_extra=off"

// qemuOpt escapes a value inside a QEMU -opt list.
func qemuOpt(v string) string { return strings.ReplaceAll(v, ",", ",,") }

// qemuArgs is the qemu argv (without the binary) for spec on a host whose
// CPU vendor is vendor (/proc/cpuinfo's vendor_id). No -daemonize: qemu
// 10 exits 1, silently, with it and spawn=deny or elevateprivileges=deny
// (the sandbox comes before the fork and setsid); vmStart detaches it.
func qemuArgs(s VMSpec, vendor string) []string {
	mem := strconv.Itoa(s.MemMiB) + "M"
	cpu := "host"
	if !s.Nested {
		switch vendor {
		case "GenuineIntel":
			cpu += ",vmx=off"
		case "AuthenticAMD":
			cpu += ",svm=off"
		}
	}
	a := []string{
		"-name", qemuOpt(s.Name),
		"-nodefaults", "-no-user-config", "-enable-kvm",
		"-machine", "q35," + q35Off + ",memory-backend=mem",
		"-cpu", cpu,
		"-smp", strconv.Itoa(s.CPUs),
		"-m", mem,
		"-object", "memory-backend-memfd,id=mem,size=" + mem + ",share=on",
		"-kernel", s.Kernel,
		"-initrd", s.Initrd,
		"-append", s.Cmdline,
		"-global", "kvm-apic.vapic=false", // else it wants kvmvapic.bin
	}
	for i, d := range s.Disks {
		id := "disk" + strconv.Itoa(i)
		cache := "writeback"
		if d.NoFlush {
			cache = "unsafe"
		}
		drive := "file=" + qemuOpt(d.Path) + ",format=" + cmp.Or(d.Format, FormatRaw) + ",if=none,id=" + id +
			",cache=" + cache + ",aio=threads,discard=unmap,detect-zeroes=unmap"
		if d.ReadOnly {
			drive += ",readonly=on"
		}
		dev := "virtio-blk-pci,drive=" + id + virtioModern
		if d.Serial != "" {
			dev += ",serial=" + qemuOpt(d.Serial)
		}
		a = append(a, "-drive", drive, "-device", dev)
	}
	if s.NetSocket != "" {
		a = append(a,
			"-netdev", "stream,id=net0,server=off,addr.type=unix,addr.path="+qemuOpt(s.NetSocket),
			// host_mtu: the guest's MTU, netd's (netd.MTU); no PXE ROM
			// (efi-virtio.rom).
			"-device", "virtio-net-pci,netdev=net0,host_mtu="+strconv.Itoa(netd.MTU)+",romfile="+virtioModern+netCtrlOff)
	}
	for i, sh := range s.Shares {
		id := "fs" + strconv.Itoa(i)
		a = append(a,
			"-chardev", "socket,id="+id+",path="+qemuOpt(s.shareSocket(sh)),
			"-device", "vhost-user-fs-pci,chardev="+id+",tag="+qemuOpt(sh.Tag))
	}
	if s.Vsock {
		// vmStart's vmchamp internal vsockd serves it, qemu reconnects when it
		// starts vhost-device-vsock again; vhost-user needs the shared
		// memory above.
		a = append(a,
			"-chardev", "socket,id=vsock,path="+s.RuntimeDir+"/"+vsockDir+"/"+vsockUserSock+",reconnect-ms="+strconv.Itoa(vsockReconnectMs),
			"-device", "vhost-user-vsock-pci,chardev=vsock"+virtioModern)
	}
	if s.Balloon {
		a = append(a, "-device", "virtio-balloon-pci,id="+balloonID+",free-page-reporting=on,deflate-on-oom=on,guest-stats-polling-interval="+strconv.Itoa(balloonStatsSecs)+virtioModern)
	}
	if s.ConsoleCap {
		a = append(a,
			"-chardev", "socket,id=console,path="+s.RuntimeDir+"/"+consoleSock,
			"-serial", "chardev:console")
	} else {
		a = append(a, "-serial", "file:"+s.ConsoleLog)
	}
	return append(a,
		"-device", "pvpanic-pci",
		"-action", "panic=shutdown",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-display", "none",
		"-pidfile", s.RuntimeDir+"/"+qemuPidFile,
		"-qmp", "unix:"+s.RuntimeDir+"/"+qmpSockFile+",server=on,wait=off",
		"-qmp", "unix:"+s.RuntimeDir+"/"+statsQMPFile+",server=on,wait=off",
	)
}

// checkSpec rejects what qemuArgs cannot express.
func checkSpec(s VMSpec) error {
	switch {
	case s.Name == "" || s.CPUs < 1 || s.MemMiB < 64:
		return fmt.Errorf("vm %q: needs a name, CPUs and memory", s.Name)
	case s.Kernel == "" || s.Initrd == "" || len(s.Disks) == 0:
		return fmt.Errorf("vm %s: needs a kernel, an initrd and a disk", s.Name)
	case s.RuntimeDir == "" || s.ConsoleLog == "":
		return fmt.Errorf("vm %s: needs a runtime dir and a console log", s.Name)
	case strings.Contains(s.RuntimeDir, ","):
		return fmt.Errorf("vm %s: runtime dir %s has a comma", s.Name, s.RuntimeDir)
	}
	for _, sh := range s.Shares {
		if sh.Tag == "" || sh.Dir == "" {
			return fmt.Errorf("vm %s: a share needs a tag and a dir", s.Name)
		}
	}
	return nil
}

// virtiofsdArgs is the virtiofsd argv (without the binary) of share sh
// on socket. The namespace sandbox works rootless.
func virtiofsdArgs(sh VMShare, socket string) []string {
	a := []string{"--socket-path=" + socket, "--shared-dir=" + sh.Dir, "--sandbox=namespace"}
	if sh.ReadOnly {
		a = append(a, "--readonly")
	}
	return a
}

// The fds a confined virtiofsd gets (startVirtiofsdConfined): its
// listening socket and the shared dir, opened by vmchamp.
const (
	confinedSockFd = 3
	confinedDirFd  = 4
)

// VirtiofsdConfine is how a confined virtiofsd (virtiofsd_sandbox=confine)
// of share sh is confined: it may open files only in the shared dir
// (read only for a read-only share) and read /proc/sys/fs/nr_open (it
// reads it at start); it connects no socket and makes no namespace. The
// dir is the fd vmchamp opened (the pinned one, VMShare.Pin), so
// Landlock's rule and what virtiofsd serves are that very dir. Without
// Landlock it does not run.
func VirtiofsdConfine(sh VMShare) ConfineProfile {
	p := ConfineProfile{RO: []string{"/proc/sys/fs/nr_open"}, NoConnect: true, NeedLandlock: true}
	dir := "/proc/self/fd/" + strconv.Itoa(confinedDirFd)
	if sh.ReadOnly {
		p.RO = append([]string{dir}, p.RO...)
	} else {
		p.RW = []string{dir}
	}
	return p
}

// virtiofsdConfineArgs is the argv after the vmchamp binary that runs
// bin (virtiofsd) confined for share sh: no sandbox of its own (no
// namespaces), the socket and the dir by the fds confinedSockFd and
// confinedDirFd, no file handles (open_by_handle_at needs a capability,
// and confine refuses it).
func virtiofsdConfineArgs(sh VMShare, bin string) []string {
	a := append([]string{"internal", "confine"}, VirtiofsdConfine(sh).Flags()...)
	a = append(a, "--", bin,
		"--fd="+strconv.Itoa(confinedSockFd),
		"--shared-dir=/proc/self/fd/"+strconv.Itoa(confinedDirFd),
		"--sandbox=none", "--inode-file-handles=never")
	if sh.ReadOnly {
		a = append(a, "--readonly")
	}
	return a
}

// cmdlineMax is the x86 kernel's COMMAND_LINE_SIZE, the NUL included.
const cmdlineMax = 2048

// KernelCmdline is base plus kv as key=value, sorted by key; an empty
// value is a bare key, a value with a space is quoted. It fails over the kernel's limit.
func KernelCmdline(base string, kv map[string]string) (string, error) {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(strings.TrimSpace(base))
	for _, k := range keys {
		v := kv[k]
		if k == "" || strings.ContainsAny(k, " \t\n\"=") || strings.ContainsAny(v, "\"\n\t") {
			return "", fmt.Errorf("kernel cmdline: bad parameter %q=%q", k, v)
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(k)
		if v == "" {
			continue
		}
		b.WriteByte('=')
		if strings.Contains(v, " ") {
			v = `"` + v + `"`
		}
		b.WriteString(v)
	}
	if b.Len() >= cmdlineMax {
		return "", fmt.Errorf("kernel cmdline: %d bytes, the limit is %d", b.Len(), cmdlineMax-1)
	}
	return b.String(), nil
}

// hostCPUVendor is /proc/cpuinfo's vendor_id, "" if unknown.
func hostCPUVendor() string {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), ":"); ok && strings.TrimSpace(k) == "vendor_id" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
