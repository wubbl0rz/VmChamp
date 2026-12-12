//go:build !linux

package main

import (
	"io"

	"github.com/wubbl0rz/VmChamp/guide"
)

// showGuide shows the whole guide as Markdown through pageText (man -l
// for the macOS port: later).
func showGuide(w io.Writer) error {
	md, err := guideMarkdown(guide.Pages)
	if err != nil {
		return err
	}
	return pageText(md, w)
}
