//go:build usbiplive

package engine

// TestUSBIPLive hands a running vm machine on this Mac the software serial
// port (usbd.Virtual) the way the bridge does: a helper in this process (no
// root: virtual devices only), the machine's vsock, guest usbip as root in
// it, vhci-hcd. Run with the machine's VMCHAMP_DIR and HOME:
//
//	VMCHAMP_USBIP_MACHINE=<name> go test -tags usbiplive -run USBIPLive -v ./internal/engine
//
// With VMCHAMP_USBIP_HELPER=1 it talks to the installed helper instead
// (usbd.Socket): hello, and an attach of a hub refused.

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbd"
)

func guestSh(t *testing.T, name, script string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	err := VMBackend{}.Exec(ctx, &out, name, ExecOptions{Command: []string{"sh", "-c", script}, Stdout: &out, Stderr: &errOut})
	t.Logf("$ %s\n%s%s", script, out.String(), errOut.String())
	if err != nil {
		t.Fatalf("%s: %v", script, err)
	}
	return out.String()
}

func TestUSBIPLive(t *testing.T) {
	name := os.Getenv("VMCHAMP_USBIP_MACHINE")
	if name == "" {
		t.Skip("VMCHAMP_USBIP_MACHINE not set")
	}
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, usbipSock)); err != nil {
		t.Fatalf("the machine has no USB/IP port (devices set before its start?): %v", err)
	}
	h := krunUSBHost(name, run)
	if os.Getenv("VMCHAMP_USBIP_HELPER") == "1" {
		c, err := usbd.Dial(context.Background(), usbd.Socket)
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
	dir, err := os.MkdirTemp("/tmp", "usbd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s := &usbd.Server{B: usbd.NewVirtual(), UID: os.Getuid(), Version: "live", Log: t.Logf}
	go s.Serve(l)
	defer l.Close()
	h.dialDaemon = func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, filepath.Join(dir, "s")) }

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
	out := guestSh(t, name, "stty -F "+tty+" raw -echo 115200 && (sleep 1; printf 'hello vmchamp usbip' > "+tty+") & timeout 10 head -c 19 "+tty)
	if !strings.Contains(out, "hello vmchamp usbip") {
		t.Fatalf("echo through the serial port: %q", out)
	}
	// Bigger: 64 KiB through and back.
	out = guestSh(t, name, "head -c 32768 /dev/urandom > /tmp/in && (sleep 1; cat /tmp/in > "+tty+") & timeout 20 head -c 32768 "+tty+" > /tmp/out; cmp /tmp/in /tmp/out && echo SAME")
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
	guestSh(t, name, "dmesg | grep -i -E 'vhci|usbip|cdc_acm' | tail -12")
	st.c.Close()
}
