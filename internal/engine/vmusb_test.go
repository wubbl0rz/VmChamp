package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// usbQMP is a fake QMP whose /machine/peripheral holds kids; it answers
// add-fd with fdset 7.
func usbQMP(t *testing.T, kids []string) (*qmpClient, <-chan string) {
	t.Helper()
	sock, cmds := fakeQMP(t, func(cmd string, _ json.RawMessage) (any, string, bool) {
		switch cmd {
		case "qom-list":
			var ks []map[string]string
			for _, k := range kids {
				ks = append(ks, map[string]string{"name": k, "type": "child<x>"})
			}
			return ks, "", false
		case "add-fd":
			return map[string]int{"fdset-id": 7, "fd": 40}, "", false
		}
		return map[string]any{}, "", false
	})
	q, err := dialQMP(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q, cmds
}

func drain(c <-chan string) []string {
	var out []string
	for {
		select {
		case s := <-c:
			out = append(out, s)
		default:
			return out
		}
	}
}

// Only the picked device is opened and handed over, by an fd; a device
// of ours no longer picked is unplugged; one that matched ambiguously
// or not at all is never opened.
func TestSyncUSB(t *testing.T) {
	var opened []string
	usbOpen = func(d usb.Device) (*os.File, error) {
		opened = append(opened, d.Node())
		return os.Open(os.DevNull)
	}
	t.Cleanup(func() { usbOpen = usb.Open })
	ant := usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009}
	key := usb.Device{Bus: 1, Addr: 6, Port: "1-3", Vendor: 0x1050, Product: 0x0407}
	twin := usb.Device{Bus: 2, Addr: 2, Port: "2-1", Vendor: 0x0403, Product: 0x6010}
	twin2 := usb.Device{Bus: 2, Addr: 3, Port: "2-2", Vendor: 0x0403, Product: 0x6010}
	specs, _ := usb.ParseList("0fcf:1009,0403:6010")
	picks := usb.Pick(specs, []usb.Device{ant, key, twin, twin2})

	q, cmds := usbQMP(t, []string{usbControllerID, "vmcusb-9-9-a3", "balloon0"})
	r, err := syncUSBOn(context.Background(), q, picks)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opened, []string{ant.Node()}) {
		t.Errorf("opened %v, want only the ANT stick (the key is not named, the twins are ambiguous)", opened)
	}
	got := strings.Join(drain(cmds), "\n")
	for _, want := range []string{`device_del {"id":"vmcusb-9-9-a3"}`, `add-fd {"opaque":"vmcusb-1-2-a5"}`,
		`"hostdevice":"/dev/fdset/7"`, `"driver":"usb-host"`, `"bus":"xhci.0"`, `remove-fd {"fdset-id":7}`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "vendorid") || strings.Contains(got, "hostbus") {
		t.Errorf("QEMU must not look for devices itself:\n%s", got)
	}
	if !slices.Equal(r.Added, []string{"vmcusb-1-2-a5"}) || !slices.Equal(r.Removed, []string{"vmcusb-9-9-a3"}) {
		t.Errorf("result %+v", r)
	}

	// No xHCI (booted without devices): nothing opened.
	opened = nil
	q, _ = usbQMP(t, []string{"balloon0"})
	if _, err := syncUSBOn(context.Background(), q, picks); !errors.Is(err, ErrNoUSBController) || opened != nil {
		t.Errorf("no controller: %v, opened %v", err, opened)
	}
}

func TestQemuArgsUSB(t *testing.T) {
	s := VMSpec{Name: "web", CPUs: 2, MemMiB: 1024, Kernel: "k", Initrd: "i", Cmdline: "c", RuntimeDir: "/r", ConsoleLog: "/c"}
	if a := strings.Join(qemuArgs(s, ""), " "); strings.Contains(a, "xhci") || strings.Contains(a, usbQMPFile) {
		t.Errorf("no devices, but %s", a)
	}
	s.USB = true
	a := strings.Join(qemuArgs(s, ""), " ")
	if !strings.Contains(a, "-device qemu-xhci,id=xhci") || !strings.Contains(a, "unix:/r/"+usbQMPFile+",server=on,wait=off") {
		t.Errorf("devices: %s", a)
	}
}

func TestDockerConfigUSB(t *testing.T) {
	o := UpOptions{Name: "vmchamp-p", Image: "i", Volumes: []string{"/p:/work"}, Network: NetAll}
	k := engineKind{seccomp: "{}", boot: "vmchamp-boot-x"}
	c, err := dockerConfig(o, k)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.HostConfig.DeviceCgroupRules) != 0 {
		t.Errorf("no devices, but rules %v", c.HostConfig.DeviceCgroupRules)
	}
	o.USB = true
	c, err = dockerConfig(o, k)
	if err != nil {
		t.Fatal(err)
	}
	h := c.HostConfig
	if !slices.Equal(h.DeviceCgroupRules, []string{"c 189:* rwm"}) || !slices.Contains(h.CapDrop, "MKNOD") || h.Privileged {
		t.Errorf("devices: rules %v, cap drop %v, privileged %v", h.DeviceCgroupRules, h.CapDrop, h.Privileged)
	}
	for _, b := range h.Binds {
		if strings.Contains(b, "/dev") {
			t.Errorf("a host /dev in the machine: %s", b)
		}
	}
	for _, d := range h.Devices {
		if d.PathOnHost != tunDevice {
			t.Errorf("a host device in the machine: %+v", d)
		}
	}
}

func TestParseUSBNodes(t *testing.T) {
	uid, gid, nodes, err := parseUSBNodes([]string{"1000:1001", "1/5", "3/127"})
	if err != nil || uid != 1000 || gid != 1001 || !slices.Equal(nodes, [][2]int{{1, 5}, {3, 127}}) {
		t.Errorf("%d %d %v %v", uid, gid, nodes, err)
	}
	for _, bad := range [][]string{nil, {"x"}, {"1000"}, {"1000:1000", "1"}, {"1000:1000", "0/1"}, {"1000:1000", "1/1000"}, {"1000:1000", "../1"}, {"-1:0"}} {
		if _, _, _, err := parseUSBNodes(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if usbMinor(1, 1) != 0 || usbMinor(2, 5) != 132 {
		t.Errorf("minors %d %d", usbMinor(1, 1), usbMinor(2, 5))
	}
}
