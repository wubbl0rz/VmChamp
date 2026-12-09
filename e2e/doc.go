// Package e2e is vmchamp's live end-to-end suite: it builds the real binary
// and drives it like a user against real machines, in XDG, HOME and runtime
// dirs of its own. Build tag vmlive; see docs/dev/testing.md:
//
//	go test -tags vmlive -count=1 -v -timeout 90m ./e2e/
package e2e
