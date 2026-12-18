//go:build krun && darwin && arm64

// Command vmchamp-krun runs one vm with libkrun on Hypervisor.framework,
// for vmchamp on macOS (internal/krun). It is the only part of vmchamp with
// cgo: tools/vmassets-darwin/build.sh builds it (build tag krun) with
// libkrun linked in, signs it and packs it into the bundle vmchamp embeds.
//
//	vmchamp-krun run < spec.json   runs the vm; its exit ends the process
//	vmchamp-krun probe             prints what this Mac can do, as JSON
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

// libkrun runs its event loop in the thread that starts the vm: the main one.
func init() { runtime.LockOSThread() }

func main() {
	// libkrun looks for libkrunfw (a kernel vmchamp does not use) by its bare
	// name, and dyld tries the current directory for that. vmchamp is started
	// in project folders, which guests can write: a planted library would run
	// here. The hardened runtime (build.sh) refuses it too.
	if err := os.Chdir("/"); err != nil {
		fail(err)
	}
	if len(os.Args) != 2 {
		usage()
	}
	switch os.Args[1] {
	case krun.CmdRun:
		fail(run())
	case krun.CmdProbe:
		p, err := probe()
		if err != nil {
			fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(p)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: vmchamp-krun run < spec.json | probe")
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "vmchamp-krun:", err)
	os.Exit(1)
}

// run runs the vm of the Spec on stdin. It only returns if that fails:
// libkrun ends the process with the vm.
func run() error {
	s, err := krun.ReadSpec(os.Stdin)
	if err != nil {
		return err
	}
	os.Stdin.Close()
	con, err := openConsole(s)
	if err != nil {
		return fmt.Errorf("console: %w", err)
	}
	// Before libkrun does anything.
	if err := confine(s); err != nil {
		return err
	}
	v, err := newVM(s, con)
	if err != nil {
		return err
	}
	l, err := krun.Listen(s.Control)
	if err != nil {
		return fmt.Errorf("control socket: %w", err)
	}
	defer l.Close() // and removes it
	if v.screen != nil {
		dl, err := v.screen.serve(s.Display.Socket)
		if err != nil {
			return fmt.Errorf("display socket: %w", err)
		}
		defer dl.Close()
	}
	if err := os.WriteFile(s.PidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return err
	}
	defer os.Remove(s.PidFile)
	go krun.Serve(l, krun.Handler{
		Powerdown: v.powerdown,
		Quit:      func() { os.Exit(0) },
		Stats:     stats,
	})
	return v.start()
}

// openConsole opens what the serial port writes to. The file stays open
// until the process ends.
func openConsole(s krun.Spec) (*os.File, error) {
	if s.ConsoleFile != "" {
		return os.OpenFile(s.ConsoleFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	}
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: s.ConsoleSocket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.File() // a copy
}
