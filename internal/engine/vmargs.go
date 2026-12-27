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
	// usbQMPFile is a third, for the USB devices (VMSyncUSB), on a vm
	// with VMSpec.USB only.
	usbQMPFile = "qmp-usb.sock"
)

// usbControllerID is the xHCI's qdev id: the bus usb-host devices go on
// is usbControllerID + ".0".
const usbControllerID = "xhci"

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
	// ConsoleCap routes the console through consoled, which caps ConsoleLog's size.
	ConsoleCap bool
	// Balloon: free page reporting returns freed guest pages to the host;
	// deflate-on-oom lets the guest reclaim them before its OOM killer.
	Balloon bool
	// USB: an xHCI controller (qemu-xhci), for the host's USB devices
	// the setting devices picks (VMSyncUSB plugs them in, live), and its
	// QMP socket usbQMPFile. Only then: its emulation is surface a guest
	// could poke at.
	USB bool
	// GPU: the setting gpu ("" none, GPUNative): gpuArgs and qemu
	// confined to its own files (QemuConfine).
	GPU       string
	GPUMemMiB int    // the GPU memory budget (GPUMemMiB)
	GPUNode   string // the host's render node (GPURenderNode)
	// Display: a screen (2D), a keyboard and a tablet, which
	// vmchamp-gpuview shows (DisplaySocket). Only libkrun on macOS has it
	// (krunSpec); QEMU ignores it.
	Display bool
	// Arch is the guest's GOARCH if it is emulated (emulatedArgs), "" the
	// host's.
	Arch string
}

// VMDisk is a raw disk image. Serial is its virtio serial: the guest's
// /sys/block/vdX/serial and /dev/disk/by-id/virtio-<Serial>.
type VMDisk struct {
	Path     string
	Format   string // FormatRaw ("") or FormatQcow2 (its backing files read-only)
	ReadOnly bool
	Serial   string // the guest's /dev/disk/by-id/virtio-<Serial>; "" none
	// NoFlush (cache=unsafe) is for a layer disk that is discarded unless its
	// VM powers off cleanly; the caller syncs the file afterwards.
	NoFlush bool
}

// VMShare is a virtiofs share: Dir on the host, mounted in the guest by
// Tag. Socket is virtiofsd's; "" = <RuntimeDir>/fs-<Tag>.sock. ReadOnly:
// virtiofsd refuses every write, whatever the guest mounts.
type VMShare struct {
	Tag, Socket string
	Dir         string
	ReadOnly    bool
	// Pin: Dir is a symlink-free real path, opened without following links,
	// and virtiofsd must serve that very dir (startVirtiofsd).
	Pin bool
}

// shareSocket is the virtiofsd socket of share sh.
func (s VMSpec) shareSocket(sh VMShare) string {
	if sh.Socket != "" {
		return sh.Socket
	}
	return s.RuntimeDir + "/fs-" + sh.Tag + ".sock"
}

// q35Off removes q35 built-ins no guest of ours uses, shrinking the attack
// surface: AHCI, SMBus, PS/2 (i8042), SMM, the VMware port and the i8254
// PIT (guests keep time by kvmclock and the local APIC timer).
const q35Off = "sata=off,smbus=off,i8042=off,smm=off,vmport=off,pit=off"

// virtioModern drops the legacy I/O-port transport and its request parsing
// (security audit, "Surface we could disable"); vhost-user-fs-pci is modern only.
const virtioModern = ",disable-legacy=on"

// netCtrlOff turns off virtio-net control commands netd never needs (VLANs, extra rx modes).
const netCtrlOff = ",ctrl_vlan=off,ctrl_rx_extra=off"

// netReconnect is the -netdev option for qemu to connect to a new netd, tried
// every netReconnectMs; a qemu without it (an older vmchamp's) never does.
const (
	netReconnect   = ",reconnect-ms="
	netReconnectMs = 500
)

// qemuOpt escapes a value inside a QEMU -opt list.
func qemuOpt(v string) string { return strings.ReplaceAll(v, ",", ",,") }

// qemuArgs is the qemu argv (without the binary) for s. No -daemonize: qemu 10
// silently exits 1 with it under spawn=deny or elevateprivileges=deny (the
// sandbox precedes the fork and setsid); vmStart detaches it instead.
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
	}
	if Emulated(s.Arch) {
		a = emulatedArgs(s)
	}
	a = append(a,
		"-smp", strconv.Itoa(s.CPUs),
		"-m", mem,
		"-object", "memory-backend-memfd,id=mem,size="+mem+",share=on",
		"-kernel", s.Kernel,
		"-initrd", s.Initrd,
		"-append", s.Cmdline,
	)
	if !Emulated(s.Arch) {
		a = append(a, "-global", "kvm-apic.vapic=false") // else it wants kvmvapic.bin
	}
	for i, d := range s.Disks {
		id := "disk" + strconv.Itoa(i)
		cache := "writeback"
		if d.NoFlush {
			cache = "unsafe"
		}
		// No werror/rerror: QEMU's default pauses the guest when the host has
		// no space for a write (io-error) and tries it again when continued
		// (vmResume), which keeps the guest's file system whole.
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
			// A netd that ended is started again (restartNetd), hence reconnect.
			"-netdev", "stream,id=net0,server=off,addr.type=unix,addr.path="+qemuOpt(s.NetSocket)+netReconnect+strconv.Itoa(netReconnectMs),
			// host_mtu matches netd.MTU; empty romfile: no PXE ROM.
			"-device", "virtio-net-pci,netdev=net0,host_mtu="+strconv.Itoa(netd.MTU)+",romfile="+virtioModern+netCtrlOff)
	}
	for i, sh := range s.Shares {
		id := "fs" + strconv.Itoa(i)
		a = append(a,
			"-chardev", "socket,id="+id+",path="+qemuOpt(s.shareSocket(sh)),
			"-device", "vhost-user-fs-pci,chardev="+id+",tag="+qemuOpt(sh.Tag))
	}
	if s.Vsock {
		// vsockd serves it and may restart, hence reconnect; vhost-user needs the shared memory above.
		a = append(a,
			"-chardev", "socket,id=vsock,path="+s.RuntimeDir+"/"+vsockDir+"/"+vsockUserSock+",reconnect-ms="+strconv.Itoa(vsockReconnectMs),
			"-device", "vhost-user-vsock-pci,chardev=vsock"+virtioModern)
	}
	if s.USB {
		a = append(a, "-device", "qemu-xhci,id="+usbControllerID,
			"-qmp", "unix:"+s.RuntimeDir+"/"+usbQMPFile+",server=on,wait=off")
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
	// Without a GPU, -display none (machines without one keep this argv).
	display := []string{"-display", "none"}
	if s.GPU != "" {
		display = gpuArgs(s.RuntimeDir, s.GPUNode, s.GPUMemMiB)
	}
	a = append(a,
		"-device", "pvpanic-pci",
		"-action", "panic=shutdown",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny")
	a = append(a, display...)
	return append(a,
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
	case s.GPU != "" && s.GPU != GPUNative:
		return fmt.Errorf("vm %s: gpu %q is no gpu mode", s.Name, s.GPU)
	case s.GPU != "" && s.GPUMemMiB < 1:
		return fmt.Errorf("vm %s: a GPU machine needs a GPU memory budget", s.Name)
	case s.GPU != "" && (s.GPUNode == "" || strings.Contains(s.GPUNode, ",")):
		return fmt.Errorf("vm %s: a GPU machine needs its render node", s.Name)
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

// VirtiofsdConfine is the Landlock profile of a confined virtiofsd
// (virtiofsd_sandbox=confine): files only in the shared dir (read only for a
// read-only share) plus /proc/sys/fs/nr_open, no connect, no namespaces. The
// dir is vmchamp's pinned fd, so Landlock's rule and the served dir are the
// same. Without Landlock it refuses to run.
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

// virtiofsdConfineArgs runs virtiofsd under confine with no sandbox of its
// own and no file handles (open_by_handle_at needs a capability confine refuses).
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

// KernelCmdline is base plus kv as sorted key=value (bare key if empty); it fails over the kernel's limit.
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
