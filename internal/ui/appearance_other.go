//go:build !darwin

package ui

// systemLight: only macOS has a desktop appearance vmchamp reads; on
// Linux the terminal's answer is all theme auto goes by.
func systemLight() (light, ok bool) { return false, false }
