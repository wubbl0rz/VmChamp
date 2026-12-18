package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// usbIDPrefix starts the qdev id of every usb-host device VMSyncUSB
// plugs in; the rest is the host device's port and address, so a
// replugged device (a new address) is a new one.
const usbIDPrefix = "vmcusb-"

// usbQdevID is the qdev id of host device d in a vm.
func usbQdevID(d usb.Device) string {
	return usbIDPrefix + d.Port + "-a" + strconv.Itoa(d.Addr)
}

// USBSync is what VMSyncUSB did.
type USBSync struct {
	Added, Removed []string // the devices' qdev ids
	// Failed are the devices that could not be plugged in, by their node
	// (usb.Device.Node); one that could not be unplugged, by qdev id.
	Failed map[string]error
	// Attached are the qdev ids of usb-host devices in the vm after it.
	Attached []string
}

// ErrNoUSBController: the vm runs without an xHCI (it booted before
// the setting devices had any): the devices wait for its next start.
var ErrNoUSBController = errors.New("the machine has no USB controller yet: the devices come with its next start")

// usbSyncWait is how long one VMSyncUSB may take.
const usbSyncWait = 10 * time.Second

// VMSyncUSB makes the usb-host devices of the running vm name those of
// picks that picked a device (usb.Pick), and only those: it unplugs
// (device_del) every one of ours that is not, and plugs in each that is
// missing.
func VMSyncUSB(ctx context.Context, name string, picks []usb.Match) (USBSync, error) {
	h, ok := hyper.(usbPlugger)
	if !ok {
		return USBSync{}, fmt.Errorf("vm %s: %s passes no USB devices to a vm", name, hyper.name())
	}
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return USBSync{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, usbSyncWait)
	defer cancel()
	return h.syncUSB(ctx, name, run, picks)
}

// syncUSB is VMSyncUSB on qemu. vmchamp opens each device's node itself
// (usb.Open: that very node, read-write) and hands QEMU the fd (add-fd,
// hostdevice=/dev/fdset/N); QEMU never looks for a device by itself, so it
// gets no other device and no other node.
func (qemu) syncUSB(ctx context.Context, _, run string, picks []usb.Match) (USBSync, error) {
	q, err := dialQMP(ctx, filepath.Join(run, usbQMPFile))
	if err != nil {
		return USBSync{}, ErrNoUSBController
	}
	defer q.Close()
	return syncUSBOn(ctx, q, picks)
}

// usbOpen opens a device for VMSyncUSB (tests replace it).
var usbOpen = usb.Open

// syncUSBOn is syncUSB on the QMP connection q.
func syncUSBOn(ctx context.Context, q *qmpClient, picks []usb.Match) (USBSync, error) {
	var r USBSync
	var kids []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := q.Execute(ctx, "qom-list", map[string]any{"path": "/machine/peripheral"}, &kids); err != nil {
		return r, err
	}
	var have []string
	controller := false
	for _, k := range kids {
		switch {
		case k.Name == usbControllerID:
			controller = true
		case strings.HasPrefix(k.Name, usbIDPrefix):
			have = append(have, k.Name)
		}
	}
	if !controller {
		return r, ErrNoUSBController
	}
	want := map[string]usb.Device{}
	for _, m := range picks {
		if m.Device != nil {
			want[usbQdevID(*m.Device)] = *m.Device
		}
	}
	for _, id := range have {
		if _, ok := want[id]; ok {
			r.Attached = append(r.Attached, id)
			continue
		}
		if err := q.Execute(ctx, "device_del", map[string]any{"id": id}, nil); err != nil {
			r.Attached = append(r.Attached, id)
			r.failed(id, fmt.Errorf("unplugging: %w", err))
			continue
		}
		r.Removed = append(r.Removed, id)
	}
	for _, id := range sortedKeys(want) {
		if slices.Contains(have, id) {
			continue
		}
		if err := plugUSB(ctx, q, id, want[id]); err != nil {
			r.failed(want[id].Node(), err)
			continue
		}
		r.Added = append(r.Added, id)
		r.Attached = append(r.Attached, id)
	}
	slices.Sort(r.Attached)
	return r, nil
}

func (r *USBSync) failed(id string, err error) {
	if r.Failed == nil {
		r.Failed = map[string]error{}
	}
	r.Failed[id] = err
}

// plugUSB plugs host device d into the vm as id: by an fd vmchamp
// opened, in a fdset of its own that goes again right after (the device
// keeps its copy).
func plugUSB(ctx context.Context, q *qmpClient, id string, d usb.Device) error {
	f, err := usbOpen(d)
	if err != nil {
		return err
	}
	defer f.Close()
	var set struct {
		FdsetID int `json:"fdset-id"`
	}
	if err := q.ExecuteFD(ctx, "add-fd", map[string]any{"opaque": id}, &set, f); err != nil {
		return fmt.Errorf("handing QEMU %s: %w", d.Node(), err)
	}
	defer q.Execute(ctx, "remove-fd", map[string]any{"fdset-id": set.FdsetID}, nil)
	return q.Execute(ctx, "device_add", map[string]any{
		"driver": "usb-host", "id": id, "bus": usbControllerID + ".0",
		"hostdevice": "/dev/fdset/" + strconv.Itoa(set.FdsetID),
	}, nil)
}

// sortedKeys are m's keys, sorted.
func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
