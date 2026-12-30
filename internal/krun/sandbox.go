package krun

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// The helper's sandbox (Seatbelt, as Apple's own daemons and browsers use
// it). libkrun's virtio-fs opens whatever path a guest's request makes: it
// takes names with "../" and follows links. A guest's own kernel sends
// neither, but root in the guest can have another one, and the helper runs as
// the Mac's user. So nothing but the files of its Spec is open to it, and a
// hole in any of libkrun's devices leads no further either.

// Sandbox is the profile for s, for this process, whose paths must be real ones (no links: the
// kernel compares them with what a file is called in the end), and the
// values of its params, as name, value, name, value, ….
func (s Spec) Sandbox() (profile string, params []string) {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	// Of itself only: its use (stats), and the go runtime's signals.
	b.WriteString("(allow process-info* signal (target self))\n(allow sysctl-read)\n")
	n := 0
	// allow lets ops happen to path, or below it.
	allow := func(ops, filter, path string) {
		name := "P" + strconv.Itoa(n)
		n++
		// A param, so that no path can be read as a rule.
		params = append(params, name, path)
		fmt.Fprintf(&b, "(allow %s (%s (param %q)))\n", ops, filter, name)
	}
	const read, write = "file-read*", "file-read* file-write*"
	allow(read, "literal", s.Kernel)
	allow(read, "literal", s.Initrd)
	for _, d := range s.Disks {
		if d.ReadOnly {
			allow(read, "literal", d.Path)
		} else {
			allow(write, "literal", d.Path)
		}
		for _, p := range d.Backing {
			allow(read, "literal", p)
		}
	}
	for _, sh := range s.Shares {
		if sh.ReadOnly {
			allow(read, "subpath", sh.Dir)
		} else {
			// A hard link needs its own permission at both ends.
			allow(write+" file-link file-clone", "subpath", sh.Dir)
		}
	}
	if s.Net != "" {
		allow("network-outbound", "literal", s.Net)
	}
	const serve = write + " network-bind network-inbound"
	allow(serve, "literal", s.Control)
	for _, v := range s.Vsock {
		allow(serve, "literal", v.Socket)
	}
	if s.Display != nil {
		allow(serve, "literal", s.Display.Socket)
		// The frames' shared memory (ShmPrefix and this process's pid: not
		// another vm's): made, sized, mapped and unlinked at once; the
		// viewer gets it as an fd.
		allow("ipc-posix-shm-read* ipc-posix-shm-write-create ipc-posix-shm-write-data ipc-posix-shm-write-unlink", "ipc-posix-name-prefix", ShmPrefix+strconv.Itoa(os.Getpid())+".")
	}
	allow(write, "literal", s.PidFile)
	return b.String(), params
}
