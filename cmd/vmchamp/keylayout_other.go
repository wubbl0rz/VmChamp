//go:build !darwin

package main

import "github.com/wubbl0rz/VmChamp/internal/guest"

// hostKeyboardLayout: only macOS's vm machines have a screen of their own.
func hostKeyboardLayout() guest.Keyboard { return guest.Keyboard{} }
