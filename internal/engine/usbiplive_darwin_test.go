//go:build usbiplive

package engine

// TestUSBIPLive hands a running vm machine on this Mac the software serial
// port (usbd.Virtual) the way the bridge does: a helper in this process (no
// root: virtual devices only), the machine's vsock, guest usbip as root in
// it, vhci-hcd. Run with the machine's HOME, its VMCHAMP_DIR as
// VMCHAMP_USBIP_DIR and its run dir as VMCHAMP_TEST_USER_RUN:
//
//	VMCHAMP_USBIP_MACHINE=<name> go test -tags usbiplive -run USBIPLive -v ./internal/engine
//
// With VMCHAMP_USBIP_HELPER=1 it talks to the installed helper instead
// (usbd.Socket): hello, and an attach of a hub refused.

import (
	"bytes"
	"cmp"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

func guestSh(t *testing.T, name, script string) string {
	t.Helper()
	out, err := guestTry(t, name, script)
	if err != nil {
		guestTry(t, name, "ps -eo pid,ppid,pgid,sid,stat,wchan:32,args | grep -v ']$'; sudo dmesg | tail -15")
		t.Fatalf("%s: %v", script, err)
	}
	return out
}

func guestTry(t *testing.T, name, script string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	err := VMBackend{}.Exec(ctx, &out, name, ExecOptions{Command: []string{"sh", "-c", script}, Stdout: &out, Stderr: &errOut})
	t.Logf("$ %s\n%s%s", script, out.String(), errOut.String())
	return out.String(), err
}

func TestUSBIPLive(t *testing.T) {
	name := os.Getenv("VMCHAMP_USBIP_MACHINE")
	if name == "" {
		t.Skip("VMCHAMP_USBIP_MACHINE not set")
	}
	// The tests drop VMCHAMP_DIR (noenv_test.go): the machine's comes again.
	t.Setenv("VMCHAMP_DIR", os.Getenv("VMCHAMP_USBIP_DIR"))
	old := hyper
	hyper = krunHV{} // the tests' is qemu's (hypervisor_test.go)
	defer func() { hyper = old }()
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, usbipSock)); err != nil {
		t.Fatalf("the machine has no USB/IP port (devices set before its start?): %v", err)
	}
	h := krunUSBHost(name, run)
	if os.Getenv("VMCHAMP_USBIP_HELPER") == "1" {
		c, err := usbd.Dial(context.Background(), cmp.Or(os.Getenv("VMCHAMP_USBIP_SOCK"), usbd.Socket))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		v, err := c.Hello()
		t.Logf("installed helper: %q %v", v, err)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := h.dialGuest(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// The Mac's hub at 02100000 (05ac:800b): never.
		_, err = c.Attach(0x02100000, "05ac:800b", conn.(*net.UnixConn))
		t.Logf("attach of a hub: %v", err)
		if err == nil || !strings.Contains(err.Error(), "hub") {
			t.Fatalf("a hub was attached: %v", err)
		}
		return
	}
	// VMCHAMP_USBIP_SOCK: a helper of its own (sudo vmchamp-usbd usbd --uid
	// UID --listen PATH --virtual); else one in this process.
	sock := os.Getenv("VMCHAMP_USBIP_SOCK")
	if sock == "" {
		dir, err := os.MkdirTemp("/tmp", "usbd")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		sock = filepath.Join(dir, "s")
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &usbd.Server{B: traceBackend{usbd.NewVirtual(), t}, UID: os.Getuid(), Version: "live", Log: t.Logf}
		go s.Serve(l)
		defer l.Close()
	}
	h.dialDaemon = func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, sock) }

	sp, _ := usb.ParseSpec("1209:0001")
	d := usb.Device{Port: usbd.LocationString(usbd.VirtualLocation), Bus: 0xfe, Addr: 1, Vendor: 0x1209, Product: 0x0001, Serial: "VMCHAMP0001"}
	picks := usb.Pick([]usb.Spec{sp}, []usb.Device{d})
	st := &usbipState{ids: map[string]int{}}
	start := time.Now()
	r, err := usbipSync(context.Background(), h, st, picks)
	t.Logf("attach took %s: %+v", time.Since(start), r)
	if err != nil || len(r.Added) != 1 {
		t.Fatalf("attach: %+v %v", r, err)
	}
	var tty string
	for i := 0; i < 20 && tty == ""; i++ {
		out := guestSh(t, name, "ls /dev/ttyACM* 2>/dev/null || true")
		tty = strings.TrimSpace(strings.Split(out, "\n")[0])
		if tty == "" {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if tty == "" {
		guestSh(t, name, "dmesg | tail -30; lsusb 2>/dev/null || cat /sys/kernel/debug/usb/devices 2>/dev/null | head; true")
		t.Fatal("no /dev/ttyACM*")
	}
	guestSh(t, name, "uname -r; cat /sys/devices/platform/vhci_hcd.0/status | head -3; ls -l /sys/bus/usb/devices/ | head; cat /sys/bus/usb/devices/*/idVendor /sys/bus/usb/devices/*/product 2>/dev/null")
	guestSh(t, name, "sudo chmod 666 "+tty+"; ls -l "+tty)
	if d, err := time.ParseDuration(os.Getenv("VMCHAMP_USBIP_HOLD")); err == nil {
		t.Logf("holding %s for %s", tty, d)
		time.Sleep(d)
		st.c.Close()
		return
	}
	// One open of the port for both ways, in a subshell: ssh's shell leads
	// a session, its open would make the port its terminal.
	out := guestSh(t, name, "(exec 3<>"+tty+"; stty raw -echo clocal 115200 <&3; printf hello-vmchamp-usbip >&3; timeout -s KILL 10 head -c 19 <&3; echo; echo rc=$?)")
	if !strings.Contains(out, "hello-vmchamp-usbip") {
		t.Fatalf("echo through the serial port: %q", out)
	}
	// Bigger: 64 KiB through and back.
	out = guestSh(t, name, "head -c 32768 /dev/urandom > /tmp/in; (exec 3<>"+tty+"; stty raw -echo clocal <&3; (cat /tmp/in >&3 &); timeout -s KILL 20 head -c 32768 <&3 > /tmp/out); cmp /tmp/in /tmp/out && echo SAME")
	if !strings.Contains(out, "SAME") {
		t.Fatalf("32 KiB through the serial port: %q", out)
	}
	// The entry goes: the device leaves the machine.
	r, err = usbipSync(context.Background(), h, st, nil)
	if err != nil || len(r.Removed) != 1 {
		t.Fatalf("detach: %+v %v", r, err)
	}
	gone := false
	for i := 0; i < 20 && !gone; i++ {
		time.Sleep(500 * time.Millisecond)
		gone = strings.TrimSpace(guestSh(t, name, "ls "+tty+" 2>/dev/null || true")) == ""
	}
	if !gone {
		t.Fatalf("%s still there after the detach", tty)
	}
	guestSh(t, name, "sudo dmesg | grep -i -E 'vhci|usbip|cdc_acm' | tail -12")
	st.c.Close()
}

// TestUSBIPLiveSticks hands the machine two software sticks (high and super
// speed) and a device the Mac does not let go of, from a helper in this
// process: a file system on each stick, and why the third is not there.
func TestUSBIPLiveSticks(t *testing.T) {
	name := os.Getenv("VMCHAMP_USBIP_MACHINE")
	if name == "" {
		t.Skip("VMCHAMP_USBIP_MACHINE not set")
	}
	t.Setenv("VMCHAMP_DIR", os.Getenv("VMCHAMP_USBIP_DIR"))
	old := hyper
	hyper = krunHV{}
	defer func() { hyper = old }()
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "usbd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := &usbd.Server{B: usbd.NewVirtual(), UID: os.Getuid(), Version: "live", Log: t.Logf}
	go s.Serve(l)
	h := krunUSBHost(name, run)
	h.dialDaemon = func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, l.Addr().String()) }
	var specs []usb.Spec
	var devs []usb.Device
	for i, loc := range []uint32{usbd.VirtualStick, usbd.VirtualStick3, usbd.VirtualBroken} {
		d := usb.Device{Port: usbd.LocationString(loc), Bus: 0xfe, Addr: 4 + i, Vendor: usbip.ACMVendor, Product: uint16(2 + i)}
		specs, devs = append(specs, d.Spec()), append(devs, d)
	}
	st := &usbipState{ids: map[string]int{}}
	start := time.Now()
	r, err := usbipSync(context.Background(), h, st, usb.Pick(specs, devs))
	t.Logf("took %s: %+v", time.Since(start), r)
	if err != nil || len(r.Added) != 2 || len(r.Failed) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	defer st.c.Close()
	time.Sleep(3 * time.Second)
	guestSh(t, name, "grep -H . /sys/bus/usb/devices/*/product /sys/bus/usb/devices/*/speed; lsblk -S; lsblk")
	out := guestSh(t, name, `for d in $(lsblk -dno NAME,TRAN | awk '$2 == "usb" {print $1}'); do
sudo mkfs.ext4 -q /dev/$d && sudo mount /dev/$d /mnt && sudo dd if=/dev/urandom of=/mnt/f bs=1M count=8 status=none && a=$(sudo sha256sum </mnt/f) &&
sudo umount /mnt && echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null && sudo mount /dev/$d /mnt && [ "$a" = "$(sudo sha256sum </mnt/f)" ] && sudo umount /mnt && echo "$d SAME"
done`)
	if strings.Count(out, "SAME") != 2 {
		t.Fatalf("the sticks: %q", out)
	}
	guestTry(t, name, "sudo dmesg | grep -iE 'usb|vhci|sd [0-9]' | tail -40")
}

// traceBackend logs every URB of its devices.
type traceBackend struct {
	usbd.Backend
	t *testing.T
}

func (b traceBackend) Capture(loc uint32) (usbd.Captured, error) {
	c, err := b.Backend.Capture(loc)
	if err != nil {
		return nil, err
	}
	return traceDev{c, b.t}, nil
}

type traceDev struct {
	usbd.Captured
	t *testing.T
}

func (d traceDev) Submit(ctx context.Context, tr usbip.Transfer) ([]byte, int, error) {
	start := time.Now()
	if os.Getenv("VMCHAMP_USBIP_TRACE") == "1" {
		d.t.Logf("urb ep %02x start", tr.EP)
	}
	in, n, err := d.Captured.Submit(ctx, tr)
	if os.Getenv("VMCHAMP_USBIP_TRACE") == "1" {
		d.t.Logf("urb ep %02x out %d inlen %d setup %x: %s, %d bytes in, n %d, %v", tr.EP, len(tr.Out), tr.InLen, setupOf(tr), time.Since(start), len(in), n, err)
	}
	return in, n, err
}

func setupOf(tr usbip.Transfer) []byte {
	if tr.Setup == nil {
		return nil
	}
	return tr.Setup[:]
}
