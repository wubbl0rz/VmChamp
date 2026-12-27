//go:build !darwin

package main

import "github.com/wubbl0rz/VmChamp/internal/guest"

// hostKeyboardLayout is the layout this host's desktop or system is set to.
func hostKeyboardLayout() guest.Keyboard { return hostKeyboard() }
