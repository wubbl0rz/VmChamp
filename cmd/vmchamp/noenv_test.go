package main

import "os"

// Tests set their dirs via XDG vars; a developer's VMCHAMP_DIR would override them.
func init() { os.Unsetenv("VMCHAMP_DIR") }
