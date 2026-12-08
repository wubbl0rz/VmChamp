package engine

import "slices"

// swapped are the backends SwapBackend put in place of the registered
// ones of their names; empty in vmchamp itself.
var swapped = map[string]Backend{}

// SwapBackend puts b in place of the registered backend of its name
// (BackendNamed, BackendOf, Registered, CapsOf) until restore is called:
// for the tests of other packages, which drive commands on a fake
// backend. vmchamp itself never calls it. Not for parallel tests.
func SwapBackend(b Backend) (restore func()) {
	i := slices.IndexFunc(allBackends, func(o Backend) bool { return o.Name() == b.Name() })
	if i < 0 {
		panic("SwapBackend: no backend " + b.Name())
	}
	old, had := allBackends[i], swapped[b.Name()]
	allBackends[i], swapped[b.Name()] = b, b
	return func() {
		allBackends[i] = old
		if had != nil {
			swapped[b.Name()] = had
		} else {
			delete(swapped, b.Name())
		}
	}
}
