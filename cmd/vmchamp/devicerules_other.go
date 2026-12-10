//go:build !linux

package main

import (
	"context"
	"errors"
)

func sudoWrite(context.Context, string, string) error {
	return errors.New("udev rules are Linux only")
}
