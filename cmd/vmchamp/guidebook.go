package main

// vmchamp help --guide: the whole guide (guide/*.md, the pages of GitHub
// and the man pages) at once in a pager: a contents page, then every page
// in guide/README.md's order, each as its man page.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/manpage"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// bookPage is one page of the book: its guide file, its man page's name
// as SEE ALSO names it (vmchamp-start(1)) and its one line.
type bookPage struct {
	file, ref, summary string
}

// guideBookPages are the guide's pages in the book's order: README.md
// (vmchamp(1)), then those guide/README.md lists, in its order, then any
// other page by name.
func guideBookPages(guideFS fs.FS) ([]bookPage, error) {
	pages, err := manPages(guideFS)
	if err != nil {
		return nil, err
	}
	summaries, order, err := guideLines(guideFS)
	if err != nil {
		return nil, err
	}
	rank := func(f string) int {
		if f == "README.md" {
			return -1
		}
		if i := slices.Index(order, f); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(pages, func(a, b manPage) int {
		if d := rank(a.file) - rank(b.file); d != 0 {
			return d
		}
		return strings.Compare(a.file, b.file)
	})
	var out []bookPage
	for _, p := range pages {
		out = append(out, bookPage{p.file, p.ref(), pageSummary(p.file, summaries)})
	}
	return out, nil
}

// guideBook is the whole guide as one roff text for man -l: a contents
// page, then every page's man page.
func guideBook(guideFS fs.FS) (string, error) {
	pages, err := guideBookPages(guideFS)
	if err != nil {
		return "", err
	}
	rendered, err := renderManPages(guideFS, "")
	if err != nil {
		return "", err
	}
	byFile := map[string]string{}
	mps, err := manPages(guideFS)
	if err != nil {
		return "", err
	}
	for _, p := range mps {
		byFile[p.file] = rendered[p.path()]
	}
	var md strings.Builder
	md.WriteString("Every page of the guide, one after the other, in this order. " +
		"The same pages are on GitHub (guide/) and, from a package, man pages.\n\n" +
		"## Contents\n\n| page | about |\n|---|---|\n")
	for _, p := range pages {
		fmt.Fprintf(&md, "| `%s` | %s |\n", p.ref, p.summary)
	}
	var b strings.Builder
	b.WriteString(manpage.Render(manpage.Page{
		Name:     "vmchamp-guide",
		Section:  7,
		Summary:  "the whole vmchamp guide, page by page",
		Source:   "vmchamp " + version.String(),
		Manual:   "vmchamp manual",
		From:     "guide/*.md",
		Markdown: md.String(),
		Link:     func(string) string { return "" },
	}))
	for _, p := range pages {
		b.WriteString(byFile[p.file])
	}
	return b.String(), nil
}

// guideMarkdown is the whole guide as Markdown, for a host without man:
// the contents, then every page.
func guideMarkdown(guideFS fs.FS) (string, error) {
	pages, err := guideBookPages(guideFS)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("vmchamp guide: every page, one after the other\n\nContents:\n\n")
	for _, p := range pages {
		fmt.Fprintf(&b, "  %-24s %s\n", p.file, p.summary)
	}
	for _, p := range pages {
		md, err := fs.ReadFile(guideFS, p.file)
		if err != nil {
			return "", err
		}
		b.WriteString("\n" + strings.Repeat("─", 72) + "\n" + p.file + "\n\n")
		b.Write(md)
	}
	return b.String(), nil
}

// pageText shows text through $PAGER (a shell command, as git runs it),
// else less, else writes it to w. less passes it through when w is no
// terminal.
func pageText(text string, w io.Writer) error {
	var cmd *exec.Cmd
	if p := strings.TrimSpace(os.Getenv("PAGER")); p != "" {
		cmd = exec.Command("/bin/sh", "-c", p)
	} else if less, err := exec.LookPath("less"); err == nil {
		cmd = exec.Command(less)
		if os.Getenv("LESS") == "" {
			// Quit when it fits one screen, as git does.
			cmd.Env = append(os.Environ(), "LESS=FRX")
		}
	} else {
		_, err := io.WriteString(w, text)
		return err
	}
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout = w
	cmd.Stderr = os.Stderr
	return runPager(cmd)
}

// runPager runs a pager or man; one the user quits early is no error.
func runPager(cmd *exec.Cmd) error {
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() < 0 {
		return nil // ended by a signal (SIGPIPE, ^C)
	}
	return err
}
