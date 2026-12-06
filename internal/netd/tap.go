package netd

// The tap client (`vmchamp internal tap`): it runs in a container's own network
// namespace (NET_ADMIN there, /dev/net/tun), makes tap0, gives it the
// guest address of netd's Network (--network), the default route via
// its gateway, the MTU and resolv.conf, and pumps its frames in the
// framing link.serve speaks (QEMU's stream netdev: a 4-byte big-endian
// length, then the Ethernet frame) over its stdin and stdout, to a
// `vmchamp internal netd --container` on the host that owns that stream (a
// hijacked exec of the engine). When the stream ends, tap0 goes with the
// process: the container is left without a network (fails closed).

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// TapMAC is tap0's MAC: fixed, so that netd's neighbour entry of the
// guest address stays right when the client starts again with a new
// tap0.
const TapMAC = "5a:94:ef:e4:0c:ee"

// TapName is the container's interface.
const TapName = "tap0"

// tapResolv is the container's resolv.conf.
const tapResolv = "/etc/resolv.conf"

// RunTap makes TapName of mtu in w, configures it and pumps frames
// between it and in/out until either ends.
func RunTap(in io.Reader, out io.Writer, w Network, mtu int) error {
	tap, err := openTap(TapName)
	if err != nil {
		return err
	}
	defer tap.Close()
	if err := configureTap(TapName, w, mtu); err != nil {
		return err
	}
	if err := writeResolv(tapResolv, w); err != nil {
		return err
	}
	return pumpTap(tap, in, out, mtu)
}

// pumpTap moves frames between tap (one frame per read and write) and
// the stream in/out (framed) until either ends; the end of in is no
// error.
func pumpTap(tap io.ReadWriter, in io.Reader, out io.Writer, mtu int) error {
	errc := make(chan error, 3)
	// tap → out: one goroutine reads frames into free buffers, another
	// writes them and flushes when no more are queued (fewer writes
	// under load).
	frames := make(chan []byte, tapBuffers)
	free := make(chan []byte, tapBuffers)
	for range cap(free) {
		free <- make([]byte, 4+mtu+header14+4)
	}
	go func() {
		for {
			buf := <-free
			n, err := tap.Read(buf[4:cap(buf)])
			if err != nil {
				errc <- fmt.Errorf("reading %s: %w", TapName, err)
				return
			}
			binary.BigEndian.PutUint32(buf, uint32(n))
			frames <- buf[:4+n]
		}
	}()
	go func() {
		w := bufio.NewWriterSize(out, 256<<10)
		for f := range frames {
			_, err := w.Write(f)
			free <- f[:cap(f)]
			if err == nil && len(frames) == 0 {
				err = w.Flush()
			}
			if err != nil {
				errc <- err
				return
			}
		}
	}()
	// in → tap
	go func() {
		r := bufio.NewReaderSize(in, 256<<10)
		var hdr [4]byte
		buf := make([]byte, maxFrame)
		for {
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				errc <- err
				return
			}
			n := int(binary.BigEndian.Uint32(hdr[:]))
			if n > len(buf) {
				errc <- fmt.Errorf("a frame of %d bytes", n)
				return
			}
			if _, err := io.ReadFull(r, buf[:n]); err != nil {
				errc <- err
				return
			}
			if _, err := tap.Write(buf[:n]); err != nil && !errors.Is(err, unix.EIO) {
				// EIO: the interface is down; the frame is dropped.
				errc <- fmt.Errorf("writing %s: %w", TapName, err)
				return
			}
		}
	}()
	return <-errc
}

// header14 is an Ethernet header's size.
const header14 = 14

// tapBuffers is how many frames from the tap may wait for the stream:
// 4 MiB at netd.MTU, in the container's memory.
const tapBuffers = 64

// writeResolv makes path name netd's DNS (w's gateway): in place if it is a file (a
// bind mount of the engine's, which cannot be replaced), else (a
// symlink, as to systemd-resolved's stub, which has no DNS here) a file
// put in its place. It follows no symlink.
func writeResolv(path string, w Network) error {
	data := []byte("nameserver " + w.Gateway().String() + "\n")
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == nil {
		f := os.NewFile(uintptr(fd), path)
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	if !errors.Is(err, unix.ELOOP) && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("%s: %w", path, err)
	}
	tmp := filepath.Join(filepath.Dir(path), ".resolv.conf.vmchamp")
	os.Remove(tmp)
	fd, err = unix.Open(tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
