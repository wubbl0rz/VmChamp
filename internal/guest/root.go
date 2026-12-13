// Package guest holds the tools that run in a machine from the guest
// binary (the host's own vmchamp), so they update without a new base.
package guest

import "path/filepath"

// Root is the root of the files the tools read and write; tests change it.
var Root = "/"

// path is p under Root.
func path(p string) string { return filepath.Join(Root, p) }
