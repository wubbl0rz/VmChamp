package usbip

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// GuestAccept is the guest's end of one device, run as root by the host's
// bridge (vmchamp internal guest usbip): it loads vhci-hcd, listens on vsock
// port VsockPort, says "ready" on w, takes one connection from the host
// (CID 2 only: a process of the guest itself could otherwise put a device of
// its making into the kernel), imports the device and hands the connection
// to vhci-hcd. It ends then; the kernel keeps the connection.
func GuestAccept(w io.Writer, wait time.Duration) error {
	if err := LoadVHCI(); err != nil {
		return err
	}
	l, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("vsock: %w", err)
	}
	defer unix.Close(l)
	if err := unix.Bind(l, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: VsockPort}); err != nil {
		return fmt.Errorf("vsock port %d: %w", VsockPort, err)
	}
	if err := unix.Listen(l, 1); err != nil {
		return fmt.Errorf("vsock port %d: %w", VsockPort, err)
	}
	fmt.Fprintln(w, "ready")
	deadline := time.Now().Add(wait)
	var fd int
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return errors.New("no connection from the host")
		}
		pfd := []unix.PollFd{{Fd: int32(l), Events: unix.POLLIN}}
		if _, err := unix.Poll(pfd, int(left.Milliseconds())+1); err != nil && !errors.Is(err, unix.EINTR) {
			return err
		}
		if pfd[0].Revents == 0 {
			continue
		}
		nfd, sa, err := unix.Accept4(l, unix.SOCK_CLOEXEC)
		if err != nil {
			if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
				continue
			}
			return err
		}
		if vm, ok := sa.(*unix.SockaddrVM); !ok || vm.CID != unix.VMADDR_CID_HOST {
			unix.Close(nfd)
			continue // not the host's
		}
		fd = nfd
		break
	}
	f := os.NewFile(uintptr(fd), "usbip")
	defer f.Close()
	// The handshake may not hang (the host takes the device from macOS
	// first); the kernel's receive must not time out.
	tv := unix.NsecToTimeval(int64(25 * time.Second))
	unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &tv)
	d, err := Import(fdRW(fd))
	if err != nil {
		return err
	}
	var zero unix.Timeval
	unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &zero)
	unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &zero)
	port, err := Attach(fd, d)
	if err != nil {
		return err
	}
	if err := waitUsed(port, 8*time.Second); err != nil {
		return err
	}
	fmt.Fprintf(w, "attached %04x:%04x on port %d\n", d.Vendor, d.Product, port)
	return nil
}

// fdRW reads and writes a socket by its fd (os.File would put a vsock
// socket into Go's poller, which knows no AF_VSOCK addresses).
type fdRW int

func (f fdRW) Read(b []byte) (int, error) {
	n, err := unix.Read(int(f), b)
	if n == 0 && err == nil && len(b) > 0 {
		return 0, io.EOF
	}
	if n < 0 {
		n = 0
	}
	return n, err
}

func (f fdRW) Write(b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := unix.Write(int(f), b[n:])
		if err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}
