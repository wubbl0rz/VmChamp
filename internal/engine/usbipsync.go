package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// A vm on libkrun gets USB devices over USB/IP (a Mac has no other way):
// the root helper (package usbd) takes each device from macOS and serves it
// on a vsock connection into the guest, where vmchamp's guest binary hands it
// to vhci-hcd. The helper keeps a device only as long as the bridge's
// connection to it lasts: the bridge that ends (the machine stopped) leaves
// none behind.

// usbipSock is the vsock socket a vm with the setting devices has: the
// guest's port usbip.VsockPort. Without it the vm booted without devices.
var usbipSock = fmt.Sprintf("vsock-%d.sock", usbip.VsockPort)

// usbipDaemon is the helper's socket (tests replace it).
var usbipDaemon = usbd.Socket

// usbipWait bounds one device's attach.
const usbipWait = 30 * time.Second

// usbipHost is what usbipSync does things with (tests replace them).
type usbipHost struct {
	dialDaemon func(ctx context.Context) (*usbd.Client, error)
	// dialGuest connects to the guest's usbip.VsockPort.
	dialGuest func(ctx context.Context) (net.Conn, error)
	// guest runs vmchamp internal guest usbip as root in the machine; it
	// writes "ready" on stdout once it listens.
	guest func(ctx context.Context, stdout io.Writer) error
	// unmount has macOS unmount a disk ("disk4") of a device it gives away.
	unmount func(ctx context.Context, disk string) error
}

// usbipState is what one machine's bridge has with the helper.
type usbipState struct {
	mu  sync.Mutex
	c   *usbd.Client
	ids map[string]int // by usbipKey: the helper's attachment
}

// usbipStates are the states by runtime dir.
var usbipStates sync.Map

func usbipStateOf(run string) *usbipState {
	st, _ := usbipStates.LoadOrStore(run, &usbipState{ids: map[string]int{}})
	return st.(*usbipState)
}

// usbipKey tells devices apart: where it is plugged in, and the entry.
func usbipKey(d usb.Device, sp usb.Spec) string { return d.Port + "/" + sp.String() }

// ErrUSBHelper: the helper does not answer.
var ErrUSBHelper = errors.New("the USB helper is not installed: vmchamp setup installs it")

// usbipSync makes the devices in the machine those picks picked.
func usbipSync(ctx context.Context, h usbipHost, st *usbipState, picks []usb.Match) (USBSync, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var r USBSync
	if st.c == nil {
		c, err := h.dialDaemon(ctx)
		if errors.Is(err, usbd.ErrNotInstalled) {
			return r, ErrUSBHelper
		}
		if err != nil {
			return r, err
		}
		if _, err := c.Hello(); err != nil {
			c.Close()
			return r, err
		}
		st.c = c
		clear(st.ids)
	}
	fail := func(err error) (USBSync, error) {
		// A helper that went away (or was updated) is dialed anew.
		st.c.Close()
		st.c = nil
		return r, err
	}
	var specs []string
	for _, m := range picks {
		specs = append(specs, m.Spec.String())
	}
	if err := st.c.Claim(specs); err != nil {
		return fail(err)
	}
	alive, err := st.c.List()
	if err != nil {
		return fail(err)
	}
	for k, id := range st.ids {
		if !slices.ContainsFunc(alive, func(a usbd.Attached) bool { return a.ID == id }) {
			delete(st.ids, k) // unplugged, or the guest let go of it
		}
	}
	want := map[string]usb.Match{}
	for _, m := range picks {
		if m.Device != nil {
			want[usbipKey(*m.Device, m.Spec)] = m
		}
	}
	for k, id := range st.ids {
		if _, ok := want[k]; ok {
			continue
		}
		if err := st.c.Detach(id); err != nil {
			r.failed(k, fmt.Errorf("giving it back: %w", err))
			r.Attached = append(r.Attached, k)
			continue
		}
		delete(st.ids, k)
		r.Removed = append(r.Removed, k)
	}
	for _, k := range sortedKeys(want) {
		m := want[k]
		if _, ok := st.ids[k]; ok {
			r.Attached = append(r.Attached, k)
			continue
		}
		id, err := usbipAttach(ctx, h, st.c, *m.Device, m.Spec)
		if err != nil {
			r.failed(m.Device.Node(), err)
			continue
		}
		st.ids[k] = id
		r.Added = append(r.Added, k)
		r.Attached = append(r.Attached, k)
	}
	slices.Sort(r.Attached)
	return r, nil
}

// usbipAttach puts device d (entry sp) into the machine: the guest listens,
// the helper gets the connection to it.
func usbipAttach(ctx context.Context, h usbipHost, c *usbd.Client, d usb.Device, sp usb.Spec) (int, error) {
	loc, err := usbd.ParseLocation(d.Port)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, usbipWait)
	defer cancel()
	// A stick taken from macOS while it is mounted loses what is not
	// written yet. One in use stays the Mac's.
	for _, disk := range d.Disks {
		if err := h.unmount(ctx, disk); err != nil {
			return 0, err
		}
	}
	ready := make(chan struct{})
	out := &readyWriter{ready: ready}
	done := make(chan error, 1)
	go func() { done <- h.guest(ctx, out) }()
	select {
	case <-ready:
	case err := <-done:
		return 0, guestErr(usbipGuestErr(err), out.tail())
	case <-ctx.Done():
		return 0, fmt.Errorf("in the machine: %w", ctx.Err())
	}
	conn, err := h.dialGuest(ctx)
	if err != nil {
		cancel()
		<-done
		return 0, err
	}
	sc, ok := conn.(syscall.Conn)
	if !ok {
		conn.Close()
		cancel()
		<-done
		return 0, errors.New("vsock: not a socket")
	}
	id, err := c.Attach(loc, sp.String(), sc)
	conn.Close() // the helper has its own
	gerr := <-done
	if err != nil {
		return 0, err
	}
	if gerr != nil {
		c.Detach(id)
		return 0, guestErr(gerr, out.tail())
	}
	return id, nil
}

// guestErr is err of guest usbip with the tail of its output, as one line
// safe for the terminal: root in the guest writes both (OSC 52 would set
// the host's clipboard at the next vmchamp status).
func guestErr(err error, tail string) error {
	return cleanErr{msg: ui.Clean("in the machine: " + err.Error() + tail), err: err}
}

// cleanErr is err with msg, a cleaned message, as its text.
type cleanErr struct {
	msg string
	err error
}

func (e cleanErr) Error() string { return e.msg }
func (e cleanErr) Unwrap() error { return e.err }

// usbipGuestErr is why guest usbip ended before it listened.
func usbipGuestErr(err error) error {
	if err == nil {
		return errors.New("ended before it listened")
	}
	return err
}

// readyWriter is guest usbip's stdout: it closes ready at "ready" and
// keeps the rest for messages.
type readyWriter struct {
	mu    sync.Mutex
	ready chan struct{}
	buf   []byte
	seen  bool
}

func (w *readyWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) < 4096 {
		w.buf = append(w.buf, b...)
	}
	if !w.seen && strings.Contains(string(w.buf), "ready\n") {
		w.seen = true
		close(w.ready)
	}
	return len(b), nil
}

func (w *readyWriter) tail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := strings.TrimSpace(strings.Replace(string(w.buf), "ready\n", "", 1))
	if s == "" {
		return ""
	}
	return ": " + s
}

// unmountDisk is usbipHost.unmount: diskutil, as the user.
func unmountDisk(ctx context.Context, disk string) error {
	out, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", "unmountDisk", disk).CombinedOutput()
	if err != nil {
		l, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return cleanErr{msg: ui.Clean(fmt.Sprintf("macOS still uses its %s, eject it in the Finder: %.200s", disk, cmp.Or(l, err.Error()))), err: err}
	}
	return nil
}

// krunUSBHost is usbipHost for the vm name with the runtime dir run.
func krunUSBHost(name, run string) usbipHost {
	return usbipHost{
		unmount:    unmountDisk,
		dialDaemon: func(ctx context.Context) (*usbd.Client, error) { return usbd.Dial(ctx, usbipDaemon) },
		dialGuest: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			c, err := d.DialContext(ctx, "unix", filepath.Join(run, usbipSock))
			if err != nil {
				return nil, fmt.Errorf("vsock: %w", err)
			}
			return c, nil
		},
		guest: func(ctx context.Context, stdout io.Writer) error {
			var errOut HeadBuffer
			err := VMBackend{}.Exec(ctx, io.Discard, name, ExecOptions{
				Command: []string{plan.GuestBin, "internal", "guest", "usbip"},
				Stdout:  stdout, Stderr: &errOut,
			})
			if e := strings.TrimSpace(errOut.String()); err != nil && e != "" {
				err = fmt.Errorf("%w: %.300s", err, e)
			}
			return err
		},
	}
}

// usbipSyncVM is syncUSB on libkrun.
func usbipSyncVM(ctx context.Context, name, run string, picks []usb.Match) (USBSync, error) {
	if _, err := os.Stat(filepath.Join(run, usbipSock)); err != nil {
		return USBSync{}, ErrNoUSBController
	}
	return usbipSync(ctx, krunUSBHost(name, run), usbipStateOf(run), picks)
}
