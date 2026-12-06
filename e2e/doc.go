// Package e2e is vmchamp's end-to-end live suite: it builds the real
// vmchamp binary and drives it, as a user would, against real machines
// (the vm backend; docker and podman where an engine is reachable), in
// XDG, HOME and runtime dirs of its own. Its tests carry the build tag
// vmlive; docs/dev/testing.md says how to run them and what they need:
//
//	go test -tags vmlive -count=1 -v -timeout 90m ./e2e/
package e2e
