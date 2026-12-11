//go:build !linux

package guest

// Wallpaper: the desktop runs only in a Linux machine.
func Wallpaper(path string) error { return errGuestOS }
