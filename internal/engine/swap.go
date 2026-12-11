package engine

import "slices"

// swapped are the backends SwapBackend installed; empty in vmchamp itself.
var swapped = map[string]Backend{}

// SwapBackend replaces the registered backend of b's name until restore,
// so other packages' tests can drive commands on a fake. Not for parallel tests.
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
