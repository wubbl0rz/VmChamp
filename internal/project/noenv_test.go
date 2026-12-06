package project

import "os"

// The tests make their own dirs by the XDG vars (or VMCHAMP_DIR, by
// t.Setenv): a VMCHAMP_DIR of the developer's would win over them.
func init() { os.Unsetenv("VMCHAMP_DIR") }
