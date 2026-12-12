package main

import (
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/wubbl0rz/VmChamp/guide"
)

// showGuide shows the whole guide: as man pages through man -l (its
// pager: $MANPAGER, $PAGER or less; none when w is no terminal), else,
// without man, as Markdown through pageText.
func showGuide(w io.Writer) error {
	man, err := exec.LookPath("man")
	if err != nil {
		md, err := guideMarkdown(guide.Pages)
		if err != nil {
			return err
		}
		return pageText(md, w)
	}
	book, err := guideBook(guide.Pages)
	if err != nil {
		return err
	}
	cmd := exec.Command(man, "-l", "-")
	cmd.Stdin = strings.NewReader(book)
	cmd.Stdout = w
	cmd.Stderr = os.Stderr
	return runPager(cmd)
}
