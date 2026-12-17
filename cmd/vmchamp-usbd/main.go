//go:build usbd && darwin && cgo

// Command vmchamp-usbd is vmchamp's USB helper on a Mac (package usbd): a
// root daemon of launchd that takes USB devices from macOS and serves them
// over USB/IP into vm machines. IOKit reads the devices (internal/usbd/iokit),
// libusb, linked in, takes and drives them (internal/usbd/libusb).
// tools/vmassets-darwin/build.sh builds it (build tag usbd) into the macOS
// bundle; vmchamp setup installs it with sudo after a question.
//
//	vmchamp-usbd usbd --uid UID                 launchd's job (socket "Listeners")
//	vmchamp-usbd usbd --uid UID --listen PATH   the same on a socket of its own
//	vmchamp-usbd usbd --uid UID [--listen PATH] --virtual
//	                                            software devices only, for tests
//	                                            (launchd's job too: a test plist)
package main

/*
#include <launch.h>
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"time"
	"unsafe"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbd/iokit"
)

// version is set by build.sh.
var version = "unknown"

// idle: launchd starts it again at the next connection.
const idle = 60 * time.Second

func main() {
	if err := os.Chdir("/"); err != nil {
		fail(err)
	}
	if len(os.Args) < 2 || os.Args[1] != "usbd" {
		fmt.Fprintln(os.Stderr, "usage: vmchamp-usbd usbd --uid UID [--listen PATH] [--virtual]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("usbd", flag.ExitOnError)
	uid := fs.Int("uid", -1, "the only user it answers")
	listen := fs.String("listen", "", "a socket of its own instead of launchd's")
	virtual := fs.Bool("virtual", false, "software devices only (tests)")
	fs.Parse(os.Args[2:])
	if *uid < 0 {
		fail(errors.New("--uid is needed"))
	}
	var l *net.UnixListener
	var err error
	if *listen != "" {
		os.Remove(*listen)
		l, err = net.ListenUnix("unix", &net.UnixAddr{Name: *listen, Net: "unix"})
		if err == nil {
			err = os.Chmod(*listen, 0o666) // the peer's uid is checked
		}
	} else {
		l, err = launchdSocket()
	}
	if err != nil {
		fail(err)
	}
	var b usbd.Backend
	if *virtual {
		b = usbd.NewVirtual()
	} else if b, err = iokit.New(); err != nil {
		fail(err)
	}
	s := &usbd.Server{B: b, UID: *uid, Version: version, Idle: idle,
		Log: func(f string, a ...any) { fmt.Fprintf(os.Stderr, "vmchamp-usbd: "+f+"\n", a...) }}
	if *listen != "" {
		s.Idle = 0
	}
	fail(s.Serve(l))
}

// launchdSocket is the socket launchd made for the job ("Listeners").
func launchdSocket() (*net.UnixListener, error) {
	name := C.CString("Listeners")
	defer C.free(unsafe.Pointer(name))
	var fds *C.int
	var n C.size_t
	if r := C.launch_activate_socket(name, &fds, &n); r != 0 {
		return nil, fmt.Errorf("launchd's socket: error %d (not started by launchd?)", int(r))
	}
	defer C.free(unsafe.Pointer(fds))
	if n != 1 {
		return nil, fmt.Errorf("launchd gave %d sockets", int(n))
	}
	f := os.NewFile(uintptr(*fds), "launchd")
	defer f.Close()
	ln, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		ln.Close()
		return nil, errors.New("launchd's socket is not a unix socket")
	}
	return ul, nil
}

func fail(err error) {
	if err == nil {
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "vmchamp-usbd:", err)
	os.Exit(1)
}
