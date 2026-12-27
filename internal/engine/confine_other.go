//go:build !linux

package engine

import "errors"

// Confine is `vmchamp internal confine`: Landlock and seccomp are Linux's.
func Confine(p ConfineProfile, bin string, args []string) error {
	return errors.New("confine: not supported on this OS")
}

// NoExec does nothing here: seccomp is Linux's.
func NoExec() error { return nil }
