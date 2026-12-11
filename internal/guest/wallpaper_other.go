//go:build !linux

package guest

import "context"

// Wallpaper: the desktop runs only in a Linux machine.
func Wallpaper(_ context.Context, path string) error { return errGuestOS }
