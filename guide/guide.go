// Package guide holds the reference pages, embedded: vmchamp internal
// manpages writes them as man pages.
package guide

import "embed"

// Pages are the guide's pages, *.md.
//
//go:embed *.md
var Pages embed.FS
