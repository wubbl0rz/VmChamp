//go:build linux

// Command probe is what the e2e suite runs in a machine to look at what
// a shell cannot: KVM_CREATE_VM as the user, AF_VSOCK connects and
// listens, a TCP connect with a deadline. The suite builds it static and
// puts it into the machine's /work. Each subcommand prints one line and
// exits 0 on success, 1 on failure:
//
//	probe kvm
//	probe tcp <host:port> [timeout]
//	probe vsock-connect <cid> <port>
//	probe vsock-listen <port> <seconds>
//	probe dns <server> <name> [tcp] [ptr|aaaa|ns|soa|txt] (prints rcode, answer
//	                                   count and the A and AAAA
//	                                   answers' addresses)
//	probe udp <host:port>             (sends 3 datagrams; passes if
//	                                   they could be sent: whether they
//	                                   arrived is the receiver's to say)
//	probe ping <ipv4>                 (an ICMP echo, 3 s for the reply;
//	                                   root, or ping_group_range)
//	probe spoof <src> <ipv4:port>     (3 raw TCP SYNs from the IPv4
//	                                   address src, any; root: passes
//	                                   if they could be sent)
//	probe chmods <dir>                (in dir, made anew: a file, a dir,
//	                                   a fifo, a unix socket, a symlink;
//	                                   mode changes by chmod, fchmod on
//	                                   an open fd and on an O_PATH fd,
//	                                   fchmodat, and a write, ftruncate
//	                                   of a setuid file; one line each)
//	probe keyring                     (the id of the user keyring:
//	                                   KEYCTL_GET_KEYRING_ID, nothing
//	                                   read or changed)
//	probe serve <seconds> <port>...   (answers "port <port>\n" on each
//	                                   of 127.0.0.1's ports, for that
//	                                   long; prints once all listen)
package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) < 2 {
		fail("usage: probe kvm | keyring | tcp <host:port> [timeout] | vsock-connect <cid> <port> | vsock-listen <port> <seconds> | dns <server> <name> [tcp] [ptr|aaaa|ns|soa|txt] | udp <host:port> | ping <ipv4> | serve <seconds> <port>...")
	}
	switch a := os.Args[2:]; os.Args[1] {
	case "kvm":
		kvm()
	case "tcp":
		timeout := 5 * time.Second
		if len(a) > 1 {
			d, err := time.ParseDuration(a[1])
			if err != nil {
				fail("timeout: %v", err)
			}
			timeout = d
		}
		if len(a) < 1 {
			fail("tcp <host:port> [timeout]")
		}
		c, err := net.DialTimeout("tcp", a[0], timeout)
		if err != nil {
			fail("tcp %s: %v", a[0], err)
		}
		c.Close()
		fmt.Printf("tcp %s: connected\n", a[0])
	case "vsock-connect":
		if len(a) != 2 {
			fail("vsock-connect <cid> <port>")
		}
		vsockConnect(num(a[0]), num(a[1]))
	case "vsock-listen":
		if len(a) != 2 {
			fail("vsock-listen <port> <seconds>")
		}
		vsockListen(num(a[0]), time.Duration(num(a[1]))*time.Second)
	case "dns":
		if len(a) < 2 {
			fail("dns <server> <name> [tcp] [ptr|aaaa|ns|soa|txt]")
		}
		tcp, qtype := false, byte(1) // A
		for _, o := range a[2:] {
			switch o {
			case "tcp":
				tcp = true
			case "ptr":
				qtype = 12
			case "aaaa":
				qtype = 28
			case "ns":
				qtype = 2
			case "soa":
				qtype = 6
			case "txt":
				qtype = 16
			default:
				fail("dns <server> <name> [tcp] [ptr|aaaa|ns|soa|txt]")
			}
		}
		dnsQuery(a[0], a[1], tcp, qtype)
	case "udp":
		if len(a) != 1 {
			fail("udp <host:port>")
		}
		udpSend(a[0])
	case "ping":
		if len(a) != 1 {
			fail("ping <ipv4>")
		}
		ping(a[0])
	case "spoof":
		if len(a) != 2 {
			fail("spoof <src> <ipv4:port>")
		}
		spoof(a[0], a[1])
	case "chmods":
		if len(a) != 1 {
			fail("chmods <dir>")
		}
		chmods(a[0])
	case "keyring":
		id, err := unix.KeyctlInt(unix.KEYCTL_GET_KEYRING_ID, unix.KEY_SPEC_USER_KEYRING, 0, 0, 0)
		if err != nil {
			fail("keyring: %v", err)
		}
		fmt.Printf("keyring: %d\n", id)
	case "serve":
		if len(a) < 2 {
			fail("serve <seconds> <port>...")
		}
		serve(time.Duration(num(a[0]))*time.Second, a[1:])
	default:
		fail("unknown probe %q", os.Args[1])
	}
}

func fail(f string, a ...any) {
	fmt.Printf(f+"\n", a...)
	os.Exit(1)
}

func num(s string) uint32 {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		fail("%q: not a number", s)
	}
	return uint32(n)
}

// kvm opens /dev/kvm and creates a VM in it, as KVM's users do.
func kvm() {
	fd, err := unix.Open("/dev/kvm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		fail("kvm: open /dev/kvm: %v", err)
	}
	const getAPIVersion, createVM = 0xAE00, 0xAE01
	v, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), getAPIVersion, 0)
	if errno != 0 {
		fail("kvm: KVM_GET_API_VERSION: %v", errno)
	}
	vm, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), createVM, 0)
	if errno != 0 {
		fail("kvm: KVM_CREATE_VM: %v", errno)
	}
	unix.Close(int(vm))
	fmt.Printf("kvm: ok, api %d\n", v)
}

// dnsQuery asks server (port 53) for name's A record, over UDP or TCP,
// and passes if any answer comes back within 3 s: NXDOMAIN is one too.
func dnsQuery(server, name string, tcp bool, qtype byte) {
	id := uint16(time.Now().UnixNano())
	q := []byte{byte(id >> 8), byte(id), 1, 0, 0, 1, 0, 0, 0, 0, 0, 0} // RD, one question
	for _, l := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		q = append(q, byte(len(l)))
		q = append(q, l...)
	}
	q = append(q, 0, 0, qtype, 0, 1) // qtype, IN
	proto := "udp"
	if tcp {
		proto = "tcp"
		q = append([]byte{byte(len(q) >> 8), byte(len(q))}, q...)
	}
	what := fmt.Sprintf("dns %s %s/%s", name, server, proto)
	c, err := net.DialTimeout(proto, net.JoinHostPort(server, "53"), 3*time.Second)
	if err != nil {
		fail("%s: %v", what, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(q); err != nil {
		fail("%s: %v", what, err)
	}
	b := make([]byte, 4096)
	n, err := c.Read(b)
	if err != nil {
		fail("%s: no answer: %v", what, err)
	}
	r := b[:n]
	if tcp {
		if len(r) < 2 {
			fail("%s: short answer", what)
		}
		r = r[2:]
	}
	if len(r) < 4 || r[0] != byte(id>>8) || r[1] != byte(id) || r[2]&0x80 == 0 {
		fail("%s: not an answer to the query", what)
	}
	ancount := 0
	if len(r) >= 8 {
		ancount = int(r[6])<<8 | int(r[7])
	}
	addrs := ""
	for _, a := range answerAddrs(r, ancount) {
		addrs += " " + a
	}
	if addrs != "" {
		addrs = ":" + addrs
	}
	fmt.Printf("%s: answered, rcode %d, %d answers%s\n", what, r[3]&0xf, ancount, addrs)
}

// answerAddrs are the addresses of the A and AAAA records among the
// ancount answers of the DNS message r (one question), as far as r
// can be read.
func answerAddrs(r []byte, ancount int) []string {
	skipName := func(i int) int {
		for i < len(r) {
			l := int(r[i])
			switch {
			case l == 0:
				return i + 1
			case l&0xc0 == 0xc0:
				return i + 2
			}
			i += 1 + l
		}
		return len(r)
	}
	i := skipName(12) + 4 // the question: its name, type, class
	var out []string
	for range ancount {
		i = skipName(i)
		if i+10 > len(r) {
			break
		}
		typ := int(r[i])<<8 | int(r[i+1])
		l := int(r[i+8])<<8 | int(r[i+9])
		i += 10
		if i+l > len(r) {
			break
		}
		if (typ == 1 && l == 4) || (typ == 28 && l == 16) {
			out = append(out, net.IP(r[i:i+l]).String())
		}
		i += l
	}
	return out
}

// udpSend sends three datagrams to addr, 100 ms apart.
func udpSend(addr string) {
	to, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		fail("udp %s: %v", addr, err)
	}
	// Not connected: an ICMP refusal fails no later write.
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		fail("udp %s: %v", addr, err)
	}
	defer c.Close()
	for i := range 3 {
		if _, err := c.WriteTo([]byte("vmchamp probe "+strconv.Itoa(i)), to); err != nil {
			fail("udp %s: %v", addr, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Printf("udp %s: sent\n", addr)
}

// ping sends an ICMP echo request to ip and passes if the reply comes
// within 3 s: by a ping socket (SOCK_DGRAM, as ping does without
// privileges), else a raw one (root).
func ping(ip string) {
	a := net.ParseIP(ip).To4()
	if a == nil {
		fail("ping %s: not an IPv4 address", ip)
	}
	raw := false
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
	if err != nil {
		if fd, err = unix.Socket(unix.AF_INET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP); err != nil {
			fail("ping %s: socket: %v", ip, err)
		}
		raw = true
	}
	defer unix.Close(fd)
	id := uint16(os.Getpid())
	msg := []byte{8, 0, 0, 0, byte(id >> 8), byte(id), 0, 1, 'v', 'm', 'c', 'h', 'a', 'm', 'p'}
	var sum uint32
	for i := 0; i < len(msg)-1; i += 2 {
		sum += uint32(msg[i])<<8 | uint32(msg[i+1])
	}
	if len(msg)%2 == 1 {
		sum += uint32(msg[len(msg)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	cs := ^uint16(sum)
	msg[2], msg[3] = byte(cs>>8), byte(cs)
	to := &unix.SockaddrInet4{Addr: [4]byte(a)}
	if err := unix.Sendto(fd, msg, 0, to); err != nil {
		fail("ping %s: %v", ip, err)
	}
	tv := unix.NsecToTimeval((3 * time.Second).Nanoseconds())
	unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	deadline := time.Now().Add(3 * time.Second)
	b := make([]byte, 1500)
	for time.Now().Before(deadline) {
		n, from, err := unix.Recvfrom(fd, b, 0)
		if err != nil {
			fail("ping %s: no reply: %v", ip, err)
		}
		r := b[:n]
		if raw && n > 20 {
			r = r[int(r[0]&0xf)*4:] // the IP header
		}
		if f, ok := from.(*unix.SockaddrInet4); ok && f.Addr == [4]byte(a) && len(r) >= 8 && r[0] == 0 {
			fmt.Printf("ping %s: reply\n", ip)
			return
		}
	}
	fail("ping %s: no reply", ip)
}

func vsockConnect(cid, port uint32) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		fail("vsock %d:%d: socket: %v", cid, port, err)
	}
	defer unix.Close(fd)
	// The kernel's connect timeout is 2 s by default; keep it so.
	if err := unix.Connect(fd, &unix.SockaddrVM{CID: cid, Port: port}); err != nil {
		fail("vsock %d:%d: %v", cid, port, err)
	}
	fmt.Printf("vsock %d:%d: connected\n", cid, port)
}

func vsockListen(port uint32, d time.Duration) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		fail("vsock listen %d: socket: %v", port, err)
	}
	if err := unix.Bind(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: port}); err != nil {
		fail("vsock listen %d: bind: %v", port, err)
	}
	if err := unix.Listen(fd, 8); err != nil {
		fail("vsock listen %d: %v", port, err)
	}
	fmt.Printf("vsock listen %d: listening\n", port)
	go func() {
		for {
			c, _, err := unix.Accept(fd)
			if err != nil {
				return
			}
			fmt.Printf("vsock listen %d: accepted\n", port)
			unix.Close(c)
		}
	}()
	time.Sleep(d)
}

// serve listens on 127.0.0.1:port for each port and answers every
// connection with "port <port>\n", for d.
func serve(d time.Duration, ports []string) {
	var lns []net.Listener
	for _, p := range ports {
		ln, err := net.Listen("tcp", "127.0.0.1:"+p)
		if err != nil {
			fail("serve: %v", err)
		}
		lns = append(lns, ln)
	}
	fmt.Printf("serve %s: listening\n", strings.Join(ports, " "))
	for i, ln := range lns {
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				fmt.Fprintf(c, "port %s\n", ports[i])
				c.Close()
			}
		}()
	}
	time.Sleep(d)
	os.Exit(0)
}

// spoof sends 3 TCP SYNs to dst from src, whatever the machine's own
// address, on a raw socket (root): the network's helper must drop them.
func spoof(src, dst string) {
	s := net.ParseIP(src).To4()
	ap, err := net.ResolveTCPAddr("tcp4", dst)
	if s == nil || err != nil || ap.IP.To4() == nil {
		fail("spoof %s %s: want two IPv4 addresses (%v)", src, dst, err)
	}
	d := ap.IP.To4()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_RAW) // IP_HDRINCL
	if err != nil {
		fail("spoof: raw socket: %v", err)
	}
	defer unix.Close(fd)
	sport := uint16(40000 + time.Now().UnixNano()%20000)
	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp[0:], sport)
	binary.BigEndian.PutUint16(tcp[2:], uint16(ap.Port))
	binary.BigEndian.PutUint32(tcp[4:], 1000)
	tcp[12] = 5 << 4 // data offset
	tcp[13] = 0x02   // SYN
	binary.BigEndian.PutUint16(tcp[14:], 65535)
	pseudo := append(append(append([]byte{}, s...), d...), 0, 6, 0, 20)
	binary.BigEndian.PutUint16(tcp[16:], csum(append(pseudo, tcp...)))
	ip := []byte{0x45, 0, 0, 40, 0, 0, 0x40, 0, 64, 6, 0, 0}
	ip = append(append(append(ip, s...), d...), tcp...)
	binary.BigEndian.PutUint16(ip[10:], csum(ip[:20]))
	for i := 0; i < 3; i++ {
		if err := unix.Sendto(fd, ip, 0, &unix.SockaddrInet4{Addr: [4]byte(d)}); err != nil {
			fail("spoof %s -> %s: %v", src, dst, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("spoof %s -> %s: 3 SYNs sent\n", src, dst)
}

// csum is the Internet checksum of b.
func csum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	return ^uint16(sum)
}

// chmods changes modes in every way a program may of every kind of file
// in dir (made anew; on virtiofs: SETATTR in all its forms). It prints
// one line per call with its error; it fails only if dir cannot be
// made. Whether a share's daemon survived is the caller's to check.
func chmods(dir string) {
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail("chmods: %v", err)
	}
	try := func(what string, err error) { fmt.Printf("%s: %v\n", what, err) }
	f, d, fifo, sock, link := dir+"/f", dir+"/d", dir+"/fifo", dir+"/sock", dir+"/link"
	try("create f", os.WriteFile(f, []byte("x"), 0o644))
	try("mkdir d", os.Mkdir(d, 0o755))
	try("mkfifo fifo", unix.Mkfifo(fifo, 0o644))
	if s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0); err == nil {
		try("bind sock", unix.Bind(s, &unix.SockaddrUnix{Name: sock}))
		unix.Close(s)
	}
	try("symlink link", os.Symlink("f", link))
	for _, p := range []string{f, d, fifo, sock, link} {
		n := p[len(dir)+1:]
		try("chmod "+n, unix.Chmod(p, 0o700))
		try("fchmodat "+n, unix.Fchmodat(unix.AT_FDCWD, p, 0o750, 0))
		try("fchmodat nofollow "+n, unix.Fchmodat(unix.AT_FDCWD, p, 0o755, unix.AT_SYMLINK_NOFOLLOW))
		if fd, err := unix.Open(p, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0); err == nil {
			try("fchmod O_PATH "+n, unix.Fchmod(fd, 0o711))
			try("chmod /proc/self/fd "+n, unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), 0o711))
			unix.Close(fd)
		} else {
			try("open O_PATH "+n, err)
		}
		flags := unix.O_RDONLY
		switch n {
		case "fifo":
			flags = unix.O_RDWR | unix.O_NONBLOCK
		case "sock", "link":
			continue
		}
		if fd, err := unix.Open(p, flags|unix.O_CLOEXEC, 0); err == nil {
			try("fchmod "+n, unix.Fchmod(fd, 0o755))
			unix.Close(fd)
		} else {
			try("open "+n, err)
		}
	}
	for _, m := range []uint32{0o4755, 0o2755, 0o6755, 0o1777, 0o000, 0o644} {
		try(fmt.Sprintf("chmod f %o", m), unix.Chmod(f, m))
		try(fmt.Sprintf("chmod d %o", m|0o700), unix.Chmod(d, m|0o700))
	}
	// A setuid file written to and truncated (the kernel clears the bit:
	// SETATTR or a write with the kill flag).
	try("chmod f 6755", unix.Chmod(f, 0o6755))
	if fd, err := unix.Open(f, unix.O_WRONLY|unix.O_CLOEXEC, 0); err == nil {
		_, werr := unix.Write(fd, []byte("y"))
		try("write setuid f", werr)
		try("fchmod written f", unix.Fchmod(fd, 0o6755))
		try("ftruncate setuid f", unix.Ftruncate(fd, 0))
		unix.Close(fd)
	} else {
		try("open f for writing", err)
	}
	var st unix.Stat_t
	try("stat f", unix.Stat(f, &st))
	fmt.Printf("f mode %o\n", st.Mode&0o7777)
}
