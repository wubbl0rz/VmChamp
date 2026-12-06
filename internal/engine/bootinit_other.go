//go:build !linux

package engine

import (
	"fmt"
	"os"
)

// Init: the bootstrap's PID 1 runs only in a Linux machine.
func Init() {
	fmt.Fprintln(os.Stderr, "vmchamp: the bootstrap's init runs only on Linux")
	os.Exit(2)
}
