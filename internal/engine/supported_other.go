//go:build !linux

package engine

// thisHostName: not looked at here.
func thisHostName() string { return "" }

// elsewhereOf: an engine here runs in a VM of its own (Docker Desktop,
// Colima, podman machine) that shares the user's files: a port's
// business, not refused.
func elsewhereOf(name string) string { return "" }

// otherKernel: not looked at here (elsewhereOf).
func otherKernel(kernel string) bool { return false }

// hostCgroup1:the engine's VM has its own cgroups.
func hostCgroup1() bool { return false }
