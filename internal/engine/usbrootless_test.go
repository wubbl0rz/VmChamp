package engine

import (
	"errors"
	"slices"
	"testing"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// A rootless engine cannot make nodes: the container gets the picked
// ones bound in when it is made, no device rule, and only USB nodes.
func TestDockerConfigUSBRootless(t *testing.T) {
	o := UpOptions{Name: "vmchamp-p", Image: "i", Volumes: []string{"/p:/work"}, Network: NetAll, USB: true,
		USBNodes: []string{"/dev/bus/usb/001/005"}}
	k := engineKind{podman: true, rootless: true, seccomp: "/p.json", boot: "b"}
	c, err := dockerConfig(o, k)
	if err != nil {
		t.Fatal(err)
	}
	h := c.HostConfig
	if len(h.DeviceCgroupRules) != 0 || !slices.Contains(h.Devices, docker.Device{PathOnHost: "/dev/bus/usb/001/005", PathInContainer: "/dev/bus/usb/001/005", CgroupPermissions: "rwm"}) {
		t.Errorf("rules %v, devices %+v", h.DeviceCgroupRules, h.Devices)
	}
	if c.Config.Labels[USBNodesLabel] != "/dev/bus/usb/001/005" {
		t.Errorf("label %q", c.Config.Labels[USBNodesLabel])
	}
	for _, bad := range []string{"/dev/sda", "/dev/bus/usb/001", "/dev/bus/usb/../../sda/001", "/dev/bus/usb/001/005/x", "/dev/bus/usb/000/001"} {
		o.USBNodes = []string{bad}
		if _, err := dockerConfig(o, k); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
	// Rootful: never bound in, the nodes come live (ContainerSyncUSB).
	o.USBNodes = []string{"/dev/bus/usb/001/005"}
	c, _ = dockerConfig(o, engineKind{seccomp: "{}", boot: "b"})
	if len(c.HostConfig.Devices) != 1 || c.Config.Labels[USBNodesLabel] != "" {
		t.Errorf("rootful: %+v %q", c.HostConfig.Devices, c.Config.Labels[USBNodesLabel])
	}
}

func TestRootlessUSB(t *testing.T) {
	a := usb.Device{Bus: 1, Addr: 5}
	b := usb.Device{Bus: 1, Addr: 7} // replugged since
	r := rootlessUSB([]usb.Match{{Device: &a}, {Device: &b}, {}}, "/dev/bus/usb/001/005,/dev/bus/usb/001/006")
	if !slices.Equal(r.Attached, []string{a.Node()}) || !errors.Is(r.Failed[b.Node()], ErrUSBRecreate) || len(r.Failed) != 1 {
		t.Errorf("%+v", r)
	}
}
