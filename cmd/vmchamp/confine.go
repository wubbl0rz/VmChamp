package main

// vmchamp internal confine: runs a program confined (engine.Confine). Hidden: not
// in docs, vsockd runs vhost-device-vsock through it, vm machines their
// virtiofsd with virtiofsd_sandbox=confine.

import (
	"context"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// runConfine is `vmchamp internal confine [--no-connect] [--need-landlock] --rw
// DIR… [--ro PATH…] -- BIN [ARG…]`: it execs BIN with no_new_privs,
// Landlock (files: anything under the DIRs, reading the PATHs, BIN
// itself and the system's libraries) and a seccomp filter (with
// --no-connect, no connect at all).
func runConfine(_ context.Context, args []string) error {
	fl := newFlags("internal confine")
	var p engine.ConfineProfile
	fl.Func("rw", "a dir the program may use; repeatable", func(s string) error {
		p.RW = append(p.RW, s)
		return nil
	})
	fl.Func("ro", "a dir or file the program may read; repeatable", func(s string) error {
		p.RO = append(p.RO, s)
		return nil
	})
	fl.BoolVar(&p.NoConnect, "no-connect", false, "the program connects no socket")
	fl.BoolVar(&p.NeedLandlock, "need-landlock", false, "refuse to run the program without Landlock")
	parseFlags(fl, args)
	if len(p.RW)+len(p.RO) == 0 || fl.NArg() == 0 {
		commandError(fl.Name(), "want --rw or --ro and, after --, the program")
	}
	return engine.Confine(p, fl.Arg(0), fl.Args())
}
