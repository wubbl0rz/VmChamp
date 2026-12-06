package engine

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Init runs the bootstrap as PID 1 and powers off; it never returns.
// Only IsInit may lead here.
func Init() {
	if !IsInit() {
		fmt.Fprintln(os.Stderr, "vmchamp: not the bootstrap's init")
		os.Exit(2)
	}
	t0 := time.Now()
	logf := func(f string, a ...any) {
		fmt.Fprintf(os.Stderr, "[init %6.2fs] %s\n", time.Since(t0).Seconds(), fmt.Sprintf(f, a...))
	}
	off := func(rc int) {
		// Only emergencies on the console from now (the poweroff's last
		// line is one): kernel messages would land in the result line.
		os.WriteFile("/proc/sys/kernel/printk", []byte("1"), 0)
		if err := writeRC(rc); err != nil {
			logf("rc to the out disk: %v", err)
		}
		logf("%s%d", bootstrapRCPrefix, rc)
		// tcdrain: the line out of the serial port before the poweroff.
		unix.IoctlSetInt(2, unix.TCSBRK, 1)
		unix.Sync()
		unix.Reboot(unix.LINUX_REBOOT_CMD_POWER_OFF)
		select {}
	}
	must := func(err error, what string) {
		if err != nil {
			logf("FATAL %s: %v", what, err)
			off(1)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			logf("FATAL panic: %v", r)
			off(1)
		}
	}()

	for _, m := range []struct {
		src, dst, fs string
		flags        uintptr
		data         string
	}{
		{"proc", "/proc", "proc", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
		{"sysfs", "/sys", "sysfs", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
		{"devtmpfs", "/dev", "devtmpfs", unix.MS_NOSUID, "mode=0755"},
		{"devpts", "/dev/pts", "devpts", unix.MS_NOSUID | unix.MS_NOEXEC, "gid=5,mode=620,ptmxmode=666"},
		{"tmpfs", "/dev/shm", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
		{"tmpfs", "/run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=0755"},
	} {
		os.MkdirAll(m.dst, 0o755)
		if err := unix.Mount(m.src, m.dst, m.fs, m.flags, m.data); err != nil {
			logf("mount %s: %v", m.dst, err)
		}
	}
	// The kernel opened fds 0-2 on the cpio's dev/console; devtmpfs hides it.
	if c, err := os.OpenFile("/dev/console", os.O_RDWR, 0); err == nil {
		for fd := 0; fd < 3; fd++ {
			unix.Dup3(int(c.Fd()), fd, 0)
		}
		c.Close()
	}
	// The initramfs is a tmpfs of 50% of RAM; apt needs more.
	if err := unix.Mount("rootfs", "/", "", unix.MS_REMOUNT, "size=90%"); err != nil {
		logf("remount / size=90%%: %v", err)
	}
	b, err := os.ReadFile("/proc/cmdline")
	must(err, "cmdline")
	nc, err := parseInitNet(string(b))
	must(err, "cmdline")
	must(initModules(logf), "modules")
	must(initNetwork(nc, logf), "network")
	unix.Sethostname([]byte("vmchamp-bootstrap"))

	cmd := exec.Command("/bin/sh", initScript)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "TERM=dumb", "LANG=C.UTF-8"}
	rc := 0
	if err := cmd.Run(); err != nil {
		logf("%s: %v", initScript, err)
		rc = 1
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() > 0 {
			rc = ee.ExitCode()
		}
	}
	off(rc)
}

// writeRC writes bootstrapRCRecord(rc) to the last bytes of the disk with
// serial vmchamp-out, where the host reads it (bootstrapResult).
func writeRC(rc int) error {
	ds, _ := filepath.Glob("/sys/block/vd*")
	for _, d := range ds {
		s, err := os.ReadFile(d + "/serial")
		if err != nil || strings.TrimSpace(string(s)) != "vmchamp-out" {
			continue
		}
		f, err := os.OpenFile("/dev/"+filepath.Base(d), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		end, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(bootstrapRCRecord(rc), end-bootstrapRCSize); err != nil {
			return err
		}
		return f.Sync()
	}
	return errors.New("no disk with serial vmchamp-out")
}

// initModules loads the modules of initModuleOrder; a compressed one
// the kernel decompresses (MODULE_DECOMPRESS).
func initModules(logf func(string, ...any)) error {
	f, err := os.Open(initModuleOrder)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.TrimSpace(sc.Text())
		if p == "" {
			continue
		}
		fd, err := unix.Open(p, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		flags := 0
		if p != UncompressedModPath(p) {
			flags = unix.MODULE_INIT_COMPRESSED_FILE
		}
		err = unix.FinitModule(fd, "", flags)
		unix.Close(fd)
		if err != nil && err != unix.EEXIST {
			return fmt.Errorf("finit_module %s: %w", p, err)
		}
		logf("loaded %s", p)
	}
	return sc.Err()
}

// initNetwork brings up lo and the first NIC with n, by rtnetlink, and
// writes resolv.conf.
func initNetwork(n initNet, logf func(string, ...any)) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	nl := &rtnl{fd: fd}
	var eth *net.Interface
	for end := time.Now().Add(5 * time.Second); eth == nil; time.Sleep(50 * time.Millisecond) {
		ifs, _ := net.Interfaces()
		for i := range ifs {
			if ifs[i].Flags&net.FlagLoopback != 0 {
				if err := nl.linkUp(ifs[i].Index); err != nil {
					return fmt.Errorf("lo: %w", err)
				}
			} else if eth == nil {
				eth = &ifs[i]
			}
		}
		if eth == nil && time.Now().After(end) {
			return errors.New("no NIC")
		}
	}
	if err := nl.linkUp(eth.Index); err != nil {
		return fmt.Errorf("%s: %w", eth.Name, err)
	}
	ip := n.IP.Addr().As4()
	a := make([]byte, unix.SizeofIfAddrmsg)
	a[0] = unix.AF_INET
	a[1] = byte(n.IP.Bits())
	binary.NativeEndian.PutUint32(a[4:], uint32(eth.Index))
	a = append(a, rtattr(unix.IFA_LOCAL, ip[:])...)
	a = append(a, rtattr(unix.IFA_ADDRESS, ip[:])...)
	if err := nl.req(unix.RTM_NEWADDR, unix.NLM_F_CREATE|unix.NLM_F_EXCL, a); err != nil {
		return fmt.Errorf("address: %w", err)
	}
	gw := n.GW.As4()
	r := make([]byte, unix.SizeofRtMsg)
	r[0] = unix.AF_INET
	r[4] = unix.RT_TABLE_MAIN
	r[5] = unix.RTPROT_BOOT
	r[6] = unix.RT_SCOPE_UNIVERSE
	r[7] = unix.RTN_UNICAST
	oif := binary.NativeEndian.AppendUint32(nil, uint32(eth.Index))
	r = append(r, rtattr(unix.RTA_GATEWAY, gw[:])...)
	r = append(r, rtattr(unix.RTA_OIF, oif)...)
	if err := nl.req(unix.RTM_NEWROUTE, unix.NLM_F_CREATE|unix.NLM_F_EXCL, r); err != nil {
		return fmt.Errorf("route: %w", err)
	}
	logf("net: %s %s via %s", eth.Name, n.IP, n.GW)
	if !n.DNS.IsValid() {
		return nil
	}
	os.Remove("/etc/resolv.conf") // may be a symlink
	return os.WriteFile("/etc/resolv.conf", []byte("nameserver "+n.DNS.String()+"\n"), 0o644)
}

type rtnl struct {
	fd  int
	seq uint32
}

func rtattr(typ uint16, data []byte) []byte {
	l := unix.SizeofRtAttr + len(data)
	b := make([]byte, (l+3)&^3)
	binary.NativeEndian.PutUint16(b[0:], uint16(l))
	binary.NativeEndian.PutUint16(b[2:], typ)
	copy(b[4:], data)
	return b
}

// req sends one request and waits for its ack.
func (n *rtnl) req(typ, flags uint16, body []byte) error {
	n.seq++
	h := make([]byte, unix.SizeofNlMsghdr, unix.SizeofNlMsghdr+len(body))
	binary.NativeEndian.PutUint32(h[0:], uint32(unix.SizeofNlMsghdr+len(body)))
	binary.NativeEndian.PutUint16(h[4:], typ)
	binary.NativeEndian.PutUint16(h[6:], flags|unix.NLM_F_REQUEST|unix.NLM_F_ACK)
	binary.NativeEndian.PutUint32(h[8:], n.seq)
	if err := unix.Sendto(n.fd, append(h, body...), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 8192)
	for {
		k, _, err := unix.Recvfrom(n.fd, buf, 0)
		if err != nil {
			return err
		}
		msgs, err := parseNetlink(buf[:k])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if m.seq != n.seq || m.typ != unix.NLMSG_ERROR {
				continue
			}
			if len(m.data) < 4 {
				return errors.New("short netlink error")
			}
			if e := int32(binary.NativeEndian.Uint32(m.data)); e != 0 {
				return unix.Errno(-e)
			}
			return nil
		}
	}
}

func (n *rtnl) linkUp(idx int) error {
	b := make([]byte, unix.SizeofIfInfomsg)
	b[0] = unix.AF_UNSPEC
	binary.NativeEndian.PutUint32(b[4:], uint32(idx))
	binary.NativeEndian.PutUint32(b[8:], unix.IFF_UP)
	binary.NativeEndian.PutUint32(b[12:], unix.IFF_UP)
	return n.req(unix.RTM_NEWLINK, 0, b)
}

type nlMsg struct {
	typ  uint16
	seq  uint32
	data []byte
}

func parseNetlink(b []byte) ([]nlMsg, error) {
	var ms []nlMsg
	for len(b) >= unix.SizeofNlMsghdr {
		l := int(binary.NativeEndian.Uint32(b))
		if l < unix.SizeofNlMsghdr || l > len(b) {
			return nil, errors.New("bad netlink message")
		}
		ms = append(ms, nlMsg{binary.NativeEndian.Uint16(b[4:]), binary.NativeEndian.Uint32(b[8:]), b[unix.SizeofNlMsghdr:l]})
		b = b[min((l+3)&^3, len(b)):]
	}
	return ms, nil
}
