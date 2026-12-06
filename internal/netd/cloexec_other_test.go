//go:build !linux

package netd

// testCloexec: no SOCK_CLOEXEC in socket types here.
const testCloexec = 0
