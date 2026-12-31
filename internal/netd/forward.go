package netd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// Forward is a host listener whose connections go to the guest: Local is
// a loopback host:port (TCP) or a unix socket path (with a slash), Guest
// an ip:port in the VM.
type Forward struct {
	Local string
	Guest netip.AddrPort
}

func (f Forward) String() string { return f.Local + "=" + f.Guest.String() }

func (f Forward) unix() bool { return strings.Contains(f.Local, "/") }

// ParseForward parses LOCAL=GUEST, GUEST a port (on w's guest address)
// or ip:port in w, as in 127.0.0.1:2222=22 or
// /run/x/ssh.sock=10.0.2.15:22.
func ParseForward(s string, w Network) (Forward, error) {
	local, guest, ok := strings.Cut(s, "=")
	if !ok || local == "" || guest == "" {
		return Forward{}, fmt.Errorf("forward %q: want LOCAL=GUEST", s)
	}
	f := Forward{Local: local}
	if p, err := strconv.ParseUint(guest, 10, 16); err == nil {
		f.Guest = netip.AddrPortFrom(w.Guest(), uint16(p))
	} else if f.Guest, err = netip.ParseAddrPort(guest); err != nil || !w.Contains(f.Guest.Addr()) {
		return Forward{}, fmt.Errorf("forward %q: the guest side is a port or an address in %s", s, w.Or())
	}
	if !f.unix() {
		ap, err := netip.ParseAddrPort(local)
		if err != nil || !ap.Addr().IsLoopback() {
			return Forward{}, fmt.Errorf("forward %q: the host side is a loopback ip:port or a socket path", s)
		}
	}
	return f, nil
}

// forward is a Forward with its listener and the release of its port's
// claim (Config.Ports).
type forward struct {
	Forward
	ln      net.Listener
	release func()
}

// close closes f's listener, then gives up its port.
func (f *forward) close() error {
	err := f.ln.Close()
	if f.release != nil {
		f.release()
	}
	return err
}

// AddForward starts listening for f.
func (n *Net) AddForward(f Forward) error {
	n.mu.Lock()
	_, ok := n.forwards[f.Local]
	n.mu.Unlock()
	if ok {
		return fmt.Errorf("%s is forwarded already", f.Local)
	}
	ln, release, err := ListenForward(f, n.cfg.Ports)
	if err != nil {
		return err
	}
	return n.AddForwardListener(f, ln, release)
}

// AddForwardListener forwards what connects to ln, f's listener, which is
// taken over; release (nil: none) gives up its port's claim.
func (n *Net) AddForwardListener(f Forward, ln net.Listener, release func()) error {
	fw := &forward{f, ln, release}
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.forwards[f.Local]; ok {
		fw.close()
		return fmt.Errorf("%s is forwarded already", f.Local)
	}
	n.forwards[f.Local] = fw
	go n.accept(f, ln)
	return nil
}

// ListenForward listens for f, a TCP port claimed in p (nil: none) until
// release (nil: no claim).
func ListenForward(f Forward, p *Ports) (ln net.Listener, release func(), err error) {
	network := "tcp"
	if f.unix() {
		network = "unix"
		removeSocket(f.Local)
	}
	// Claimed before it listens: no moment where the host alias of
	// another machine could reach it unclaimed.
	port := uint16(0)
	if ap, err := netip.ParseAddrPort(f.Local); err == nil && !f.unix() {
		port = ap.Port()
	}
	if p != nil && port != 0 {
		if release, err = p.Claim(port); err != nil {
			return nil, nil, fmt.Errorf("forward %s: %w", f, err)
		}
	}
	if ln, err = net.Listen(network, f.Local); err != nil {
		if release != nil {
			release()
		}
		return nil, nil, err
	}
	if p != nil && !f.unix() && port == 0 {
		// Port 0: the kernel's choice, only known now.
		if release, err = p.Claim(uint16(ln.Addr().(*net.TCPAddr).Port)); err != nil {
			ln.Close()
			return nil, nil, fmt.Errorf("forward %s: %w", f, err)
		}
	}
	return ln, release, nil
}

// accept serves ln until it is closed.
func (n *Net) accept(f Forward, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				n.cfg.Log(fmt.Sprintf("forward %s: %v", f, err))
			}
			return
		}
		go n.forwardConn(f, c)
	}
}

// forwardConn connects the host's c to the guest.
func (n *Net) forwardConn(f Forward, c net.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	to := tcpip.FullAddress{NIC: nic, Addr: addr(f.Guest.Addr()), Port: f.Guest.Port()}
	g, err := gonet.DialContextTCP(ctx, n.stack, to, ipv4.ProtocolNumber)
	cancel()
	if err != nil {
		n.fwdLog.Deny("forward %s: %v", f, err)
		c.Close()
		return
	}
	pipe(c, g, 0, 0, nil) // the host's own: no idle limit
}

// RemoveForward stops the forward listening on local; its connections
// keep running.
func (n *Net) RemoveForward(local string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, ok := n.forwards[local]
	if !ok {
		return fmt.Errorf("%s is not forwarded", local)
	}
	delete(n.forwards, local)
	return f.close()
}

func (n *Net) closeForwards() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for k, f := range n.forwards {
		f.close()
		delete(n.forwards, k)
	}
}

// Forwards lists the forwards, by Local.
func (n *Net) Forwards() []Forward {
	n.mu.Lock()
	defer n.mu.Unlock()
	var fs []Forward
	for _, f := range n.forwards {
		fs = append(fs, f.Forward)
	}
	slices.SortFunc(fs, func(a, b Forward) int { return strings.Compare(a.Local, b.Local) })
	return fs
}

// ServeControl answers on the unix socket path, one command per line:
//
//	add LOCAL=GUEST
//	remove LOCAL
//	list
//	mode [NAME]   the network mode in force, or switch to NAME (mode.go)
//	blocked [follow | clear]   (blocked.go)
//	files      how filtered goes by its files (Config.Files): a line
//	           each, "WHAT good UNIXNANO" (the version in force, of that
//	           time) or "WHAT none" (none read without errors)
//	names      the addresses filtered's DNS handed out lately (names.go):
//	           a line each, "NAME ADDR ANSWERED UNTIL" (Unix nanoseconds)
//
// Each answer is zero or more lines (list: one forward each), then "ok"
// or "error: why"; blocked follow keeps the connection.
func (n *Net) ServeControl(ctx context.Context, path string) error {
	removeSocket(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	n.ServeControlOn(ctx, ln)
	return nil
}

// ServeControlOn is ServeControl on ln, a unix socket's listener.
func (n *Net) ServeControlOn(ctx context.Context, ln net.Listener) {
	context.AfterFunc(ctx, func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go n.control(ctx, c)
		}
	}()
}

func (n *Net) control(ctx context.Context, c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		cmd, arg, _ := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		var err error
		switch cmd {
		case "add":
			var f Forward
			if f, err = ParseForward(arg, n.cfg.Network); err == nil {
				err = n.AddForward(f)
			}
		case "remove":
			err = n.RemoveForward(arg)
		case "list":
			for _, f := range n.Forwards() {
				fmt.Fprintln(c, f)
			}
		case "mode":
			switch {
			case arg == "":
				fmt.Fprintln(c, n.Mode())
			case !strings.Contains(arg, " "):
				err = n.switchMode(arg)
			default:
				err = fmt.Errorf("mode %q: want NAME", arg)
			}
		case "files":
			if n.cfg.Files == nil || n.filtering() == nil {
				err = errors.New("not in network mode filtered")
				break
			}
			for _, l := range n.cfg.Files() {
				fmt.Fprintln(c, l)
			}
		case "names":
			var ls []string
			if ls, err = n.controlNames(); err == nil {
				for _, l := range ls {
					fmt.Fprintln(c, l)
				}
			}
		case "blocked":
			err = n.controlBlocked(ctx, c, arg)
			if arg == "follow" && err == nil {
				return
			}
		default:
			err = fmt.Errorf("unknown command %q", cmd)
		}
		if err != nil {
			fmt.Fprintf(c, "error: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		} else {
			fmt.Fprintln(c, "ok")
		}
	}
}

// controlMax caps an answer: the record of blocks, whole, takes some MiB.
const controlMax = 32 << 20

// Control sends one command to the control socket at path and returns
// the lines before "ok".
func Control(ctx context.Context, path, cmd string) ([]string, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	} else {
		c.SetDeadline(time.Now().Add(10 * time.Second))
	}
	if _, err := fmt.Fprintln(c, cmd); err != nil {
		return nil, err
	}
	var lines []string
	// The netd answering may be a machine's by now: no answer without end.
	in := &io.LimitedReader{R: c, N: controlMax}
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		l := sc.Text()
		if l == "ok" {
			return lines, nil
		}
		if e, ok := strings.CutPrefix(l, "error: "); ok {
			return nil, errors.New(e)
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if in.N <= 0 {
		return nil, errors.New("netd: its answer has no end")
	}
	return nil, errors.New("netd: no answer")
}
