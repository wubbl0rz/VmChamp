//go:build !linux

package engine

// thisHostName: not looked at here.
func thisHostName() string { return "" }

// elsewhereOf: engines here run in their own VM (Docker Desktop, Colima,
// podman machine) sharing the user's files; not refused.
func elsewhereOf(name string) string { return "" }

// otherKernel: not looked at here (elsewhereOf).
func otherKernel(kernel string) bool { return false }

// hostCgroup1: the engine's VM has its own cgroups.
func hostCgroup1() bool { return false }
