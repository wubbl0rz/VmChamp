package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// fakeUSBIP is a helper with the virtual devices and a guest that imports
// over a unix socket standing in for vsock.
type fakeUSBIP struct {
	t      *testing.T
	daemon string
	l      *net.UnixListener
	mu     sync.Mutex
	got    []usbip.DeviceInfo
	conns  []net.Conn
	fail   error // the guest's
}

func newFakeUSBIP(t *testing.T) (*fakeUSBIP, *usbd.Virtual) {
	dir, err := os.MkdirTemp("", "usbip")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	v := usbd.NewVirtual()
	dl, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "d"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s := &usbd.Server{B: v, UID: os.Getuid(), Version: "t"}
	done := make(chan struct{})
	go func() { s.Serve(dl); close(done) }()
	gl, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "g"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeUSBIP{t: t, daemon: filepath.Join(dir, "d"), l: gl}
	t.Cleanup(func() {
		dl.Close()
		<-done
		gl.Close()
		f.mu.Lock()
		for _, c := range f.conns {
			c.Close()
		}
		f.mu.Unlock()
	})
	return f, v
}

func (f *fakeUSBIP) host() usbipHost {
	return usbipHost{
		dialDaemon: func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, f.daemon) },
		dialGuest: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", f.l.Addr().String())
		},
		guest: func(ctx context.Context, out io.Writer) error {
			if f.fail != nil {
				return f.fail
			}
			io.WriteString(out, "ready\n")
			c, err := f.l.Accept()
			if err != nil {
				return err
			}
			d, err := usbip.Import(c)
			if err != nil {
				c.Close()
				return err
			}
			f.mu.Lock()
			f.got = append(f.got, d)
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			return nil
		},
	}
}

func virtualPick(t *testing.T) []usb.Match {
	sp, _ := usb.ParseSpec("1209:0001")
	d := usb.Device{Port: usbd.LocationString(usbd.VirtualLocation), Bus: 0xfe, Addr: 1, Vendor: 0x1209, Product: 0x0001, Serial: "VMCHAMP0001"}
	return usb.Pick([]usb.Spec{sp}, []usb.Device{d})
}

func TestUSBIPSync(t *testing.T) {
	f, _ := newFakeUSBIP(t)
	st := &usbipState{ids: map[string]int{}}
	ctx := context.Background()
	picks := virtualPick(t)
	r, err := usbipSync(ctx, f.host(), st, picks)
	if err != nil || len(r.Added) != 1 || len(r.Attached) != 1 || len(r.Failed) != 0 {
		t.Fatalf("first sync: %+v %v", r, err)
	}
	if len(f.got) != 1 || f.got[0].Vendor != usbip.ACMVendor {
		t.Fatalf("the guest imported %+v", f.got)
	}
	// Again: nothing new.
	if r, err = usbipSync(ctx, f.host(), st, picks); err != nil || len(r.Added) != 0 || len(r.Attached) != 1 {
		t.Fatalf("second sync: %+v %v", r, err)
	}
	// The entry went: the device goes back, the guest's connection ends.
	if r, err = usbipSync(ctx, f.host(), st, nil); err != nil || len(r.Removed) != 1 || len(r.Attached) != 0 {
		t.Fatalf("sync without picks: %+v %v", r, err)
	}
	if _, err := io.ReadAll(f.conns[0]); err != nil {
		t.Fatalf("the guest's connection: %v", err)
	}
	// Back again, then the bridge's end gives it back too.
	if r, err = usbipSync(ctx, f.host(), st, picks); err != nil || len(r.Added) != 1 {
		t.Fatalf("sync after removal: %+v %v", r, err)
	}
	st.c.Close()
	if _, err := io.ReadAll(f.conns[1]); err != nil {
		t.Fatalf("after the bridge's end: %v", err)
	}
}

// The disks of a stick are unmounted before the machine gets it; one in
// use stays the Mac's.
func TestUSBIPUnmount(t *testing.T) {
	f, _ := newFakeUSBIP(t)
	h := f.host()
	var asked []string
	var refuse error
	h.unmount = func(_ context.Context, disk string) error {
		if len(f.got) > 0 {
			t.Error("unmounted after the machine had it")
		}
		asked = append(asked, disk)
		return refuse
	}
	picks := virtualPick(t)
	picks[0].Device.Disks = []string{"disk4", "disk5"}
	st := &usbipState{ids: map[string]int{}}
	refuse = errors.New("macOS still uses its disk4")
	r, err := usbipSync(context.Background(), h, st, picks)
	if err != nil || len(r.Added) != 0 || !strings.Contains(fmtErrs(r.Failed), "still uses") || len(f.got) != 0 {
		t.Fatalf("in use: %+v %v", r, err)
	}
	asked, refuse = nil, nil
	if r, err = usbipSync(context.Background(), h, st, picks); err != nil || len(r.Added) != 1 || strings.Join(asked, " ") != "disk4 disk5" {
		t.Fatalf("%+v %v, unmounted %q", r, err, asked)
	}
}

func TestUSBIPSyncFailures(t *testing.T) {
	f, _ := newFakeUSBIP(t)
	ctx := context.Background()
	f.fail = errors.New("vhci-hcd: no controller")
	st := &usbipState{ids: map[string]int{}}
	r, err := usbipSync(ctx, f.host(), st, virtualPick(t))
	if err != nil || len(r.Failed) != 1 || !strings.Contains(fmtErrs(r.Failed), "vhci-hcd") {
		t.Fatalf("guest failure: %+v %v", r, err)
	}
	h := f.host()
	h.dialDaemon = func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, "/nonexistent/usbd.sock") }
	if _, err := usbipSync(ctx, h, &usbipState{ids: map[string]int{}}, virtualPick(t)); !errors.Is(err, ErrUSBHelper) {
		t.Fatalf("no helper: %v", err)
	}
}

func fmtErrs(m map[string]error) string {
	var s []string
	for k, e := range m {
		s = append(s, k+": "+e.Error())
	}
	return strings.Join(s, "; ")
}

func TestUSBIPSyncNoController(t *testing.T) {
	if _, err := usbipSyncVM(context.Background(), "x", t.TempDir(), virtualPick(t)); !errors.Is(err, ErrNoUSBController) {
		t.Fatalf("no vsock socket: %v", err)
	}
}

// What guest usbip prints reaches vmchamp status: no escape sequence of
// it gets there (OSC 52 would set the host's clipboard).
func TestUSBIPAttachErrClean(t *testing.T) {
	const osc = "\x1b]52;c;QQ==\x07"
	cause := errors.New("exit status 1: " + osc + "boom")
	h := usbipHost{guest: func(ctx context.Context, out io.Writer) error {
		io.WriteString(out, "x"+osc+"\nmore\x1b[2J")
		return cause
	}}
	d := usb.Device{Port: usbd.LocationString(usbd.VirtualLocation)}
	_, err := usbipAttach(context.Background(), h, nil, d, usb.Spec{})
	if err == nil || strings.ContainsAny(err.Error(), "\x1b\x07\n") || !strings.Contains(err.Error(), "boom") || !errors.Is(err, cause) {
		t.Fatalf("error %q (%v)", err, errors.Is(err, cause))
	}
}
