//go:build !linux

package engine

import "os"

// sandboxRootIs: no vm backend here.
func sandboxRootIs(pid int, dir *os.File) bool { return false }
