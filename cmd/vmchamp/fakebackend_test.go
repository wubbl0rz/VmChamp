package main

import "github.com/wubbl0rz/VmChamp/internal/engine"

// fakeBase is embedded by test backends: unimplemented methods panic (nil
// engine.Backend), but Caps is a vm's.
type fakeBase struct{ engine.Backend }

func (fakeBase) Caps() engine.Caps { return engine.CapsOf(engine.BackendVM) }
