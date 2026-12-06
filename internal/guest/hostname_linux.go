package guest

import "golang.org/x/sys/unix"

// setKernelHostname sets the kernel's hostname.
func setKernelHostname(n string) error { return unix.Sethostname([]byte(n)) }
