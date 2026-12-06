//go:build !linux

package engine

// statTun: no tun device of the engine's here.
func statTun(path string) tunState { return tunState{} }

// localEngine: an engine here runs in a VM (Docker Desktop, podman
// machine), its /dev/net/tun is the VM's (tunEngineError).
func localEngine() bool { return false }
