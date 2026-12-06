//go:build !linux

package engine

import "errors"

// ContainerBoot is `vmchamp internal container-boot`: it runs only in a Linux
// container.
func ContainerBoot(binds []string) error {
	return errors.New("container-boot: not supported on this OS")
}
