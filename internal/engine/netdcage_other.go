//go:build !linux

package engine

import "syscall"

// NetdCageCommand is `self args...`: Landlock and seccomp are Linux's, so
// here the caged netd is only a process of its own without the engine.
func NetdCageCommand(_ ConfineProfile, self string, args []string) []string {
	return append([]string{self}, args...)
}

// NetdCageAttr: no parent death signal here; the caged netd ends at the
// end of its stdin.
func NetdCageAttr() *syscall.SysProcAttr { return nil }
