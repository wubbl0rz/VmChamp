package engine

import "syscall"

// NetdCageCommand is the argv that runs `self args...` confined by p.
func NetdCageCommand(p ConfineProfile, self string, args []string) []string {
	a := append([]string{self, "internal", "confine"}, p.Flags()...)
	return append(append(a, "--", self), args...)
}

// NetdCageAttr ends the caged netd with the thread that started it, even
// one killed: the caller keeps that thread.
func NetdCageAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
