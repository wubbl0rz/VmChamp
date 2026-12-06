//go:build !linux

package netd

import (
	"errors"
	"os"
)

// errTapOS: the tap client runs only in a Linux container.
var errTapOS = errors.New("the tap client runs only on Linux")

func openTap(name string) (*os.File, error) { return nil, errTapOS }

func configureTap(name string, w Network, mtu int) error { return errTapOS }
