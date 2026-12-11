//go:build !linux

package guest

import "io"

// Desktop: the desktop runs only in a Linux machine.
func Desktop(w io.Writer, args []string) error { return errGuestOS }
