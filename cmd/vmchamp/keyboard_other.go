//go:build !linux

package main

import "github.com/wubbl0rz/VmChamp/internal/guest"

// hostKeyboard: GPU machines run on Linux hosts only.
func hostKeyboard() guest.Keyboard { return guest.Keyboard{} }
