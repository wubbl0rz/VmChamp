//go:build !linux

package guest

import (
	"errors"
	"time"
)

// The guest tools run only in a Linux machine.
var errGuestOS = errors.New("vmchamp internal guest runs only in a Linux machine")

func setRealtime(t time.Time) error { return errGuestOS }

// procAge: not known here.
func procAge() time.Duration { return 0 }

func setKernelHostname(n string) error { return errGuestOS }

// kvmAccess: no /dev/kvm here.
var kvmAccess = func(p string) bool { return false }
