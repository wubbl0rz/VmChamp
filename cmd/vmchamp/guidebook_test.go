package main

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/guide"
)

// The book's contents name every page of the guide, once, README first,
// and the book has every page's man page after it, in that order.
func TestGuideBookContents(t *testing.T) {
	files, err := fs.Glob(guide.Pages, "*.md")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := guideBookPages(guide.Pages)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != len(files) {
		t.Fatalf("contents: %d pages, the guide has %d", len(pages), len(files))
	}
	if pages[0].file != "README.md" {
		t.Errorf("contents start with %s, want README.md", pages[0].file)
	}
	book, err := guideBook(guide.Pages)
	if err != nil {
		t.Fatal(err)
	}
	// The contents page ends where the first guide page starts.
	const written = "\n.\\\" Written by"
	end := strings.Index(book, written)
	if end < 0 || !strings.HasPrefix(book, `.\"`) || !strings.Contains(book[:end], `.TH "VMCHAMP\-GUIDE" 7`) {
		t.Fatalf("the book does not start with its contents page:\n%.500s", book)
	}
	contents, rest := book[:end], book[end:]
	at := 0
	for _, p := range pages {
		if p.summary == "" {
			t.Errorf("%s: no summary in the contents", p.file)
		}
		name, _, _ := strings.Cut(p.ref, "(")
		esc := strings.ReplaceAll(name, "-", `\-`)
		if !strings.Contains(contents, esc) {
			t.Errorf("contents do not name %s", p.ref)
		}
		title := ".TH " + `"` + strings.ToUpper(esc) + `"`
		i := strings.Index(rest[at:], title)
		if i < 0 {
			t.Errorf("no page %s after the contents, in order (%s)", p.ref, p.file)
			continue
		}
		at += i + len(title)
	}
}

// Without man the guide is Markdown: the contents, then every page.
func TestGuideMarkdown(t *testing.T) {
	md, err := guideMarkdown(guide.Pages)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := guideBookPages(guide.Pages)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pages {
		b, err := fs.ReadFile(guide.Pages, p.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(md, "  "+p.file) || !strings.Contains(md, string(b)) {
			t.Errorf("%s missing from the Markdown guide", p.file)
		}
	}
}

// help <TAB> with a dash offers --guide.
func TestCompletionHelpGuide(t *testing.T) {
	for _, cur := range []string{"-", "--g"} {
		out, stderr, code := runMain(t, "internal", "complete", "help", cur)
		if code != 0 || stderr != "" || !strings.HasPrefix(out, "--guide\t") || strings.Count(out, "\n") != 1 {
			t.Errorf("help %q: exit %d, %q %s", cur, code, out, stderr)
		}
	}
}
