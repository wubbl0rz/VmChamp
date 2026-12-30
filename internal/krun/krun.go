// Package krun is what vmchamp and vmchamp-krun say to each other.
// vmchamp-krun (cmd/vmchamp-krun) runs one vm with libkrun on macOS, in a
// process of its own: vmchamp has no cgo, and libkrun ends the process
// with the vm. It reads a Spec on stdin and serves a control socket
// (control.go). Both are built from the same source.
package krun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Subcommands of vmchamp-krun.
const (
	CmdRun   = "run"   // runs the Spec on stdin until the vm ends
	CmdProbe = "probe" // prints a Probe
)

// ExitReset is the exit code of a vm that reset instead of powering off: a
// reboot or, with panic=1, a kernel panic. A power-off and Quit are 0, a vm
// that could not start is 1.
const ExitReset = 42

// Spec is a vm for vmchamp-krun. All paths are absolute: it leaves the
// directory it was started in.
type Spec struct {
	CPUs, MemMiB int
	Nested       bool   // /dev/kvm in the guest; an error where Probe.Nested is false
	Kernel       string // a plain arm64 Image
	Initrd       string
	Cmdline      string
	Disks        []Disk // the first is /dev/vda
	Net          string // netd's stream socket; "" = no NIC
	Shares       []Share
	// Vsock: ports of the guest by the unix socket that reaches them, which
	// libkrun listens on. The guest has no way out of itself over vsock.
	Vsock []VsockPort
	// Console is what the serial port's output goes to: the unix socket of
	// consoled, or a file, truncated.
	ConsoleSocket, ConsoleFile string
	// Balloon: guest pages that are free again go back to the host.
	Balloon bool
	// PidFile and Control are written and listened on once the vm is about
	// to start.
	PidFile, Control string
	// Display: a screen, keyboard and tablet for vmchamp-gpuview (display.go);
	// nil: none.
	Display *Display `json:",omitempty"`
}

// Disk is a disk image.
type Disk struct {
	Path     string
	Qcow2    bool     // else raw
	Backing  []string // the qcow2's backing files, all the way down: read-only
	ReadOnly bool
	Serial   string // the virtio serial, cut to 20 bytes; "" = libkrun's own
}

// Share is a virtiofs share of Dir, which may be the directory's number
// instead of its path, /.vol/<device>/<inode>: that names the same directory
// whatever is put in its place. ReadOnly holds against the guest's root.
type Share struct {
	Tag, Dir string
	ReadOnly bool
}

// VsockPort is the guest's vsock port Port, reached at the unix socket Socket.
type VsockPort struct {
	Port   uint32
	Socket string
}

// Probe is what this Mac and the helper can do.
type Probe struct {
	Libkrun string // its version
	Nested  bool   // Hypervisor.framework runs vms in vms: M3 or later, macOS 15 or later
	MaxCPUs int    // of one vm
}

// The limits of libkrun and of a unix socket's path on macOS.
const (
	maxCPUs    = 255
	maxSpec    = 1 << 20
	maxTag     = 36 // virtio-fs
	maxSunPath = 103
)

// Check says what is wrong with s.
func (s Spec) Check() error {
	switch {
	case s.CPUs < 1 || s.CPUs > maxCPUs:
		return fmt.Errorf("%d CPUs: 1 to %d", s.CPUs, maxCPUs)
	case s.MemMiB < 64 || s.MemMiB > 1<<24:
		return fmt.Errorf("%d MiB of memory", s.MemMiB)
	case len(s.Disks) == 0:
		return errors.New("no disk")
	case (s.ConsoleSocket == "") == (s.ConsoleFile == ""):
		return errors.New("needs a console socket or a console file, not both")
	}
	for _, p := range []struct{ what, path string }{
		{"kernel", s.Kernel}, {"initrd", s.Initrd}, {"pidfile", s.PidFile},
	} {
		if err := checkPath(p.what, p.path); err != nil {
			return err
		}
	}
	if err := checkSocket("control", s.Control); err != nil {
		return err
	}
	if s.Net != "" {
		if err := checkSocket("net", s.Net); err != nil {
			return err
		}
	}
	if s.ConsoleSocket != "" {
		if err := checkSocket("console", s.ConsoleSocket); err != nil {
			return err
		}
	} else if err := checkPath("console", s.ConsoleFile); err != nil {
		return err
	}
	if d := s.Display; d != nil {
		if err := checkSocket("display", d.Socket); err != nil {
			return err
		}
		if d.Width < MinDisplayW || d.Width > MaxDisplayW || d.Height < MinDisplayH || d.Height > MaxDisplayH {
			return fmt.Errorf("display %dx%d: %dx%d to %dx%d", d.Width, d.Height, MinDisplayW, MinDisplayH, MaxDisplayW, MaxDisplayH)
		}
	}
	if strings.ContainsRune(s.Cmdline, 0) {
		return errors.New("the kernel command line has a NUL")
	}
	for _, d := range s.Disks {
		for _, p := range append([]string{d.Path}, d.Backing...) {
			if err := checkPath("disk", p); err != nil {
				return err
			}
		}
		if strings.ContainsRune(d.Serial, 0) {
			return fmt.Errorf("disk %s: bad serial", d.Path)
		}
	}
	tags := map[string]bool{}
	for _, sh := range s.Shares {
		if sh.Tag == "" || len(sh.Tag) > maxTag || strings.ContainsRune(sh.Tag, 0) || tags[sh.Tag] {
			return fmt.Errorf("share %s: bad tag %q", sh.Dir, sh.Tag)
		}
		tags[sh.Tag] = true
		if err := checkPath("share", sh.Dir); err != nil {
			return err
		}
	}
	ports := map[uint32]bool{}
	for _, v := range s.Vsock {
		if v.Port == 0 || ports[v.Port] {
			return fmt.Errorf("vsock port %d", v.Port)
		}
		ports[v.Port] = true
		if err := checkSocket("vsock", v.Socket); err != nil {
			return err
		}
	}
	return nil
}

func checkPath(what, p string) error {
	if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return fmt.Errorf("%s: not an absolute path: %q", what, p)
	}
	return nil
}

func checkSocket(what, p string) error {
	if len(p) > maxSunPath {
		return fmt.Errorf("%s: longer than %d bytes: %s", what, maxSunPath, p)
	}
	return checkPath(what, p)
}

// ReadSpec reads and checks the JSON of a Spec. An unknown field is an
// error: the helper would ignore what vmchamp asked for.
func ReadSpec(r io.Reader) (Spec, error) {
	var s Spec
	d := json.NewDecoder(io.LimitReader(r, maxSpec))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return s, fmt.Errorf("spec: %w", err)
	}
	if err := s.Check(); err != nil {
		return s, fmt.Errorf("spec: %w", err)
	}
	return s, nil
}
