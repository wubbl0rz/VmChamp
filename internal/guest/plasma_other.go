//go:build !linux

package guest

import "io"

// Plasma: Plasma runs only in a Linux machine.
func Plasma(w io.Writer, args []string) error { return errGuestOS }
