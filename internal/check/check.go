// Package check is vmchamp self status: what vmchamp needs on this host,
// what it runs and what it takes up, with hints for what to do about it;
// and, for vmchamp status, the part of it that touches the project's
// machine (ForProject).
//
// Every check is READ-ONLY: it never downloads, never starts or
// creates anything (the builder VM, an ssh key, directories), never
// changes a file. It may be slow-ish (sizes of directories, the engine),
// but never hangs: everything that talks to something gets a timeout.
package check

import (
	"context"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Status is how an Item came out.
type Status int

const (
	Info Status = iota // just information (a number, a path)
	OK                 // a requirement that is met
	Warn               // works, but something is off; Hint says what to do
	Fail               // vmchamp cannot work like this; Hint says what to do
)

// Item is one line of the report.
type Item struct {
	Status Status
	Label  string // short, e.g. "/dev/kvm", "machines", "kvm state"
	Detail string // one line, e.g. "4 (2 running)", "12.3 GiB"
	Hint   string // what to do, for Warn and Fail; may be empty
	// Brief is what the item adds to its line in the verbose report
	// (Blocks), as in "15 cpus"; "" for nothing.
	Brief string
	// Show: an Info item's Hint is shown without --verbose too.
	Show bool
}

// Section is a titled group of items, e.g. "host", "machines".
type Section struct {
	Title string
	Items []Item
}

// Env is what the checks share, gathered once by the command.
type Env struct {
	Ctx  context.Context
	Home string
	// Project is the project of the current directory, nil if there is
	// none (check also works outside a project).
	Project *project.Project
	// Backend is the backend of the project's settings (engine.Backends),
	// "" without a project or settings.
	Backend string
	// Machines are all of vmchamp's machines, vm and containers;
	// MachinesErr is the error of listing them.
	Machines    []engine.Machine
	MachinesErr error
	// Machine is the project's machine (ForProject), nil if it has none.
	Machine *engine.Machine
	// Verbose is --verbose: checks that cost time (qemu -version)
	// run then too, not only for the backend that needs them.
	Verbose bool
}

// Sections lists the checks in the order of the report. Each is owned by
// one file of this package.
var Sections = []func(*Env) Section{
	Host,      // host.go:    OS/arch, CPUs/memory, /dev/kvm (dev1)
	Tools,     // tools.go:   ssh, ssh-keygen, the ssh key and Include (dev1)
	Engine,    // engine.go:  container engine or builder VM, images (dev2)
	Machines,  // machines.go: every machine, orphans (dev2)
	Project,   // project.go: the current project (dev3)
	Storage,   // storage.go: disk use of vmchamp's files, free space (dev3)
	Leftovers, // leftovers.go: what is left of projects that are gone (dev3)
}
