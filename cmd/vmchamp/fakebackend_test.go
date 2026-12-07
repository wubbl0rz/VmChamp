package main

import "github.com/wubbl0rz/VmChamp/internal/engine"

// fakeBase is what the tests' backends embed for the methods they do not
// implement: those panic (a nil engine.Backend), but Caps is a vm's.
type fakeBase struct{ engine.Backend }

func (fakeBase) Caps() engine.Caps { return engine.CapsOf(engine.BackendVM) }
