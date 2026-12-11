package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// usbCgroupRule lets a container machine use USB device nodes (major
// 189, usb_device): only those that are there, and only
// ContainerSyncUSB makes them (privileged, from the boot volume); the
// machine has no MKNOD and the host's /dev/bus/usb is not in it.
const usbCgroupRule = "c 189:* rwm"

// USBNodesLabel holds the host nodes (UpOptions.USBNodes) a container
// on a rootless engine got when it was made.
const USBNodesLabel = "vmchamp.usb-nodes"

// ErrUSBRecreate: a rootless engine's container has a device only as it
// was when the machine was made.
var ErrUSBRecreate = errors.New("plugged in after the machine was made: a rootless engine passes devices only to a new one (vmchamp stop, then vmchamp start --recreate)")

// usbNodePath tells whether p is a USB device node's path, as usb.Device.Node has it.
func usbNodePath(p string) bool {
	b, d, ok := strings.Cut(strings.TrimPrefix(p, "/dev/bus/usb/"), "/")
	bus, e1 := strconv.Atoi(b)
	addr, e2 := strconv.Atoi(d)
	return ok && strings.HasPrefix(p, "/dev/bus/usb/") && len(b) == 3 && len(d) == 3 && e1 == nil && e2 == nil && bus >= 1 && addr >= 1
}

// rootlessUSB is ContainerSyncUSB on a rootless engine: the picked
// devices whose node the machine got when it was made (label, comma
// separated) are attached, the others wait for a new machine.
func rootlessUSB(picks []usb.Match, label string) USBSync {
	got := strings.Split(label, ",")
	var r USBSync
	for _, m := range picks {
		if m.Device == nil {
			continue
		}
		n := m.Device.Node()
		if slices.Contains(got, n) {
			r.Attached = append(r.Attached, n)
			continue
		}
		if r.Failed == nil {
			r.Failed = map[string]error{}
		}
		r.Failed[n] = ErrUSBRecreate
	}
	slices.Sort(r.Attached)
	return r
}

// containerUSBWait is how long one ContainerSyncUSB may take.
var containerUSBWait = 30 * time.Second

// usbSyncCmd runs ContainerUSB privileged in a container machine.
var usbSyncCmd = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-usb"}

// usbNodeArg is d as ContainerUSB takes it: "BUS/ADDR".
func usbNodeArg(d usb.Device) string { return strconv.Itoa(d.Bus) + "/" + strconv.Itoa(d.Addr) }

// SyncUSB makes the USB devices the running machine name has those that
// picks picked, and only those (usb.Pick): a vm's by VMSyncUSB; a
// container's device nodes by ContainerSyncUSB, owned by uid:gid (the
// machine's user). A container that runs on a rootless engine has none.
func SyncUSB(ctx context.Context, b Backend, name string, picks []usb.Match, uid, gid int) (USBSync, error) {
	switch b := b.(type) {
	case VMBackend:
		return VMSyncUSB(ctx, name, picks)
	case DockerBackend:
		return b.ContainerSyncUSB(ctx, name, picks, uid, gid)
	}
	return USBSync{}, fmt.Errorf("%s: no USB devices on this backend", name)
}

// ContainerSyncUSB runs ContainerUSB privileged in the container name,
// from its read-only boot volume (no binary of the machine's gets the
// privilege), as uid 0 by number: it makes the picked devices' nodes in
// the machine's /dev/bus/usb and removes every other one there. When
// the helper fails (or does not end), the machine is stopped: fail
// closed, it may still hold a node it should not have.
func (b DockerBackend) ContainerSyncUSB(ctx context.Context, name string, picks []usb.Match, uid, gid int) (USBSync, error) {
	var r USBSync
	if uid < 0 || gid < 0 {
		return r, fmt.Errorf("%s: no user for the USB devices", name)
	}
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return r, err
	}
	if k, err := kindOf(cli); err != nil {
		return r, err
	} else if k.rootless {
		c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
		if err != nil {
			return r, err
		}
		return rootlessUSB(picks, c.Config.Labels[USBNodesLabel]), nil
	}
	args := []string{strconv.Itoa(uid) + ":" + strconv.Itoa(gid)}
	for _, m := range picks {
		if m.Device != nil {
			args = append(args, usbNodeArg(*m.Device))
			r.Attached = append(r.Attached, m.Device.Node())
		}
	}
	slices.Sort(r.Attached)
	err = runUSBHelper(ctx, cli, name, args)
	if err != nil && ctx.Err() == nil {
		// Fail closed: the helper did not sweep (root in the machine can
		// kill or stop it, or a hostile /dev tree makes it fail), so a
		// node the machine should not have any more may still be there.
		// The machine stops; it keeps no device it was not given.
		sctx, cancel := context.WithTimeout(context.Background(), containerUSBWait)
		defer cancel()
		if serr := b.Stop(sctx, io.Discard, name); serr != nil {
			return r, fmt.Errorf("%w; stopping the machine (so it keeps no device): %v", err, serr)
		}
		return r, fmt.Errorf("%w; the machine was stopped so it keeps no device it should not have", err)
	}
	return r, err
}

// runUSBHelper runs ContainerUSB with args, privileged, in the container
// name and waits for it, containerUSBWait at most.
func runUSBHelper(ctx context.Context, cli *docker.Client, name string, args []string) error {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: append(slices.Clip(usbSyncCmd), args...), User: "0:0", Privileged: true,
		AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return fmt.Errorf("USB devices in %s: %w", name, err)
	}
	// The machine can stop the helper (root in it): wait only so long,
	// StartExec itself does not heed ctx.
	var out HeadBuffer
	cw, err := cli.StartExecNonBlocking(x.ID, docker.StartExecOptions{OutputStream: &out, ErrorStream: &out, Context: ctx})
	if err != nil {
		return fmt.Errorf("USB devices in %s: %w", name, err)
	}
	done := make(chan error, 1)
	go func() { done <- cw.Wait() }()
	t := time.NewTimer(containerUSBWait)
	defer t.Stop()
	select {
	case err = <-done:
	case <-t.C:
		err = fmt.Errorf("timed out after %s", containerUSBWait)
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		cw.Close()
		return fmt.Errorf("USB devices in %s: %w", name, err)
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return fmt.Errorf("USB devices in %s: %w", name, err)
	}
	if in.ExitCode != 0 {
		return fmt.Errorf("USB devices in %s failed (exit %d): %s", name, in.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// parseUSBNodes reads ContainerUSB's arguments: "UID:GID", then
// "BUS/ADDR" each, both 1 to 999 (as sysfs has them).
func parseUSBNodes(args []string) (uid, gid int, nodes [][2]int, err error) {
	if len(args) == 0 {
		return 0, 0, nil, fmt.Errorf("container-usb: want UID:GID [BUS/ADDR...]")
	}
	u, g, ok := strings.Cut(args[0], ":")
	var e1, e2 error
	uid, e1 = strconv.Atoi(u)
	gid, e2 = strconv.Atoi(g)
	if !ok || e1 != nil || e2 != nil || uid < 0 || gid < 0 {
		return 0, 0, nil, fmt.Errorf("container-usb: %q: want UID:GID", args[0])
	}
	for _, a := range args[1:] {
		b, d, ok := strings.Cut(a, "/")
		bus, e1 := strconv.Atoi(b)
		addr, e2 := strconv.Atoi(d)
		if !ok || e1 != nil || e2 != nil || bus < 1 || bus > 999 || addr < 1 || addr > 999 {
			return 0, 0, nil, fmt.Errorf("container-usb: %q: want BUS/ADDR", a)
		}
		nodes = append(nodes, [2]int{bus, addr})
	}
	return uid, gid, nodes, nil
}

// usbMinor is the minor of USB device bus-addr's node.
func usbMinor(bus, addr int) uint32 { return uint32((bus-1)*128 + addr - 1) }

// usbEntry is a file in a container machine's /dev, as ContainerUSB
// finds it: Path relative to /dev ("bus/usb/001/005").
type usbEntry struct {
	Path         string
	Dir, Char    bool
	Major, Minor uint32
	Nlink        uint64
}

// usbSweep is what ContainerUSB removes from the machine's /dev, deepest
// first, so that the cgroup rule (c 189:*) finds no USB node there but
// the wanted devices' own: it removes every USB node (major 189) but a
// wanted one at its place, a wanted one that has another name too (a
// hard link the machine made: it outlives the device and would open
// whatever device gets that bus address later), and everything else
// in a bus dir (/dev/bus/usb/BBB/, subdirs included).
func usbSweep(entries []usbEntry, want map[[2]int]bool) []string {
	var rm []string
	for _, e := range entries {
		parts := strings.Split(e.Path, "/")
		inBus := len(parts) >= 4 && parts[0] == "bus" && parts[1] == "usb"
		switch {
		case inBus && len(parts) == 4 && wantedUSBNode(e, parts[2], parts[3], want):
		case inBus, e.Char && e.Major == 189:
			rm = append(rm, e.Path)
		}
	}
	slices.SortStableFunc(rm, func(a, b string) int { return strings.Count(b, "/") - strings.Count(a, "/") })
	return rm
}

// wantedUSBNode tells whether e, at bus/usb/b/a, is a wanted device's
// node, and has no other name.
func wantedUSBNode(e usbEntry, b, a string, want map[[2]int]bool) bool {
	bus, e1 := strconv.Atoi(b)
	addr, e2 := strconv.Atoi(a)
	return e1 == nil && e2 == nil && b == fmt.Sprintf("%03d", bus) && a == fmt.Sprintf("%03d", addr) &&
		want[[2]int{bus, addr}] && !e.Dir && e.Char && e.Major == 189 && e.Minor == usbMinor(bus, addr) && e.Nlink == 1
}
