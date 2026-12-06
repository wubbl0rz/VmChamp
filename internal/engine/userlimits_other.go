//go:build !linux

package engine

import "errors"

// hostUserLimits: no per-user limits of a Linux host here (an engine
// here runs in a VM of its own).
func hostUserLimits() []string { return nil }

// ContainerLimits is `vmchamp internal container-limits`: it runs only in a Linux
// container.
func ContainerLimits(kv []string) error {
	return errors.New("container-limits: not supported on this OS")
}
