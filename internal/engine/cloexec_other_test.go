//go:build !linux

package engine

// testCloexec: no SOCK_CLOEXEC in socket types here.
const testCloexec = 0
