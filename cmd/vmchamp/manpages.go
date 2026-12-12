package main

// vmchamp internal manpages DIR: the guide's pages as man pages, for
// the packages (tools/release/Dockerfile, the AUR's PKGBUILD). The
// guide is embedded (package guide), so a downloaded binary writes them
// too.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/guide"
	"github.com/wubbl0rz/VmChamp/internal/manpage"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// manPage is a guide page as a man page.
type manPage struct {
	file    string // in the guide: start.md
	name    string // vmchamp-start
	section int    // 1 for vmchamp and each command, 7 for a topic
}

// ref is the page as SEE ALSO names it: vmchamp-start(1).
func (m manPage) ref() string { return fmt.Sprintf("%s(%d)", m.name, m.section) }

// path is the page's file under a man directory: man1/vmchamp-start.1.
func (m manPage) path() string {
	return fmt.Sprintf("man%d/%s.%d", m.section, m.name, m.section)
}

// manPages are the man pages of the guide: README.md is vmchamp(1), a
// command's page vmchamp-COMMAND(1), any other page vmchamp-TOPIC(7).
func manPages(guideFS fs.FS) ([]manPage, error) {
	files, err := fs.Glob(guideFS, "*.md")
	if err != nil {
		return nil, err
	}
	var out []manPage
	for _, f := range files {
		n := strings.TrimSuffix(f, ".md")
		switch _, cmd := findDoc(n); {
		case f == "README.md":
			out = append(out, manPage{f, "vmchamp", 1})
		case cmd:
			out = append(out, manPage{f, "vmchamp-" + n, 1})
		default:
			out = append(out, manPage{f, "vmchamp-" + n, 7})
		}
	}
	return out, nil
}

// reGuideLine is a page's line in guide/README.md: its file and summary.
var reGuideLine = regexp.MustCompile(`(?m)^- \[[^\]]+\]\(([a-z-]+\.md)\)(?: \([a-z]+\))?: (.+)$`)

// guideLines are the pages guide/README.md lists: each file's summary,
// and the files in the README's order.
func guideLines(guideFS fs.FS) (summaries map[string]string, order []string, err error) {
	readme, err := fs.ReadFile(guideFS, "README.md")
	if err != nil {
		return nil, nil, err
	}
	summaries = map[string]string{}
	for _, m := range reGuideLine.FindAllStringSubmatch(string(readme), -1) {
		summaries[m[1]] = m[2]
		order = append(order, m[1])
	}
	return summaries, order, nil
}

// pageSummary is a guide page's one line: a command's summary, the
// tagline for README.md, else its line in guide/README.md ("": none).
func pageSummary(file string, summaries map[string]string) string {
	if file == "README.md" {
		return strings.TrimSuffix(tagline, ".")
	}
	if d, ok := findDoc(strings.TrimSuffix(file, ".md")); ok {
		return d.summary
	}
	return summaries[file]
}

// renderManPages renders the guide's pages: their files under a man
// directory and their text. date is the pages' date, "" for none.
func renderManPages(guideFS fs.FS, date string) (map[string]string, error) {
	pages, err := manPages(guideFS)
	if err != nil {
		return nil, err
	}
	summaries, _, err := guideLines(guideFS)
	if err != nil {
		return nil, err
	}
	byFile := map[string]manPage{}
	for _, p := range pages {
		byFile[p.file] = p
	}
	out := map[string]string{}
	for _, p := range pages {
		md, err := fs.ReadFile(guideFS, p.file)
		if err != nil {
			return nil, err
		}
		body, usage := manBody(string(md))
		summary := pageSummary(p.file, summaries)
		see := []string{"vmchamp(1)"}
		if p.file == "README.md" {
			usage = []string{"vmchamp COMMAND [options]", "vmchamp --version"}
			see = nil
		}
		if summary == "" {
			return nil, fmt.Errorf("guide/%s: no summary (its line in guide/README.md)", p.file)
		}
		var bad []string
		link := func(target string) string {
			if strings.Contains(target, "://") {
				return ""
			}
			f, _, _ := strings.Cut(target, "#")
			if f == "" {
				return "" // an anchor on the same page
			}
			lp, ok := byFile[path.Clean(f)]
			if !ok {
				bad = append(bad, target)
				return ""
			}
			return lp.ref()
		}
		text := manpage.Render(manpage.Page{
			Name:     p.name,
			Section:  p.section,
			Summary:  summary,
			Synopsis: usage,
			Date:     date,
			Source:   "vmchamp " + version.String(),
			Manual:   "vmchamp manual",
			From:     "guide/" + p.file,
			Markdown: body,
			Link:     link,
			SeeAlso:  see,
		})
		if len(bad) > 0 {
			return nil, fmt.Errorf("guide/%s links to no page: %s", p.file, strings.Join(bad, ", "))
		}
		out[p.path()] = text
	}
	return out, nil
}

// manBody is a guide page's Markdown for its man page, and its usage
// lines: without the title (# heading) and the ## Usage heading, whose
// block loses its Usage lines to the SYNOPSIS.
func manBody(md string) (body string, usage []string) {
	lines := strings.Split(md, "\n")
	if len(lines) > 0 && strings.HasPrefix(lines[0], "# ") {
		lines = lines[1:]
	}
	at := slices.Index(lines, "## Usage")
	if at < 0 {
		return strings.Join(lines, "\n"), nil
	}
	lines = slices.Delete(lines, at, at+1)
	// The block after it: its first lines are the usage ("Usage: vmchamp
	// start ...", then lines indented as far), then an empty line.
	for at < len(lines) && strings.TrimSpace(lines[at]) == "" {
		at++
	}
	if at >= len(lines) || !strings.HasPrefix(lines[at], "```") {
		return strings.Join(lines, "\n"), nil
	}
	from := at + 1
	to := from
	for to < len(lines) {
		l := lines[to]
		if u, ok := strings.CutPrefix(l, "Usage: "); ok && to == from {
			usage = append(usage, u)
		} else if strings.HasPrefix(l, "       vmchamp ") && to > from {
			usage = append(usage, strings.TrimSpace(l))
		} else {
			break
		}
		to++
	}
	for to < len(lines) && strings.TrimSpace(lines[to]) == "" {
		to++
	}
	lines = slices.Delete(lines, from, to)
	return strings.Join(lines, "\n"), usage
}

// manDate is the pages' date: that of SOURCE_DATE_EPOCH (a reproducible
// build's time), else none, so that the same binary always writes the
// same pages.
func manDate() (string, error) {
	s := os.Getenv("SOURCE_DATE_EPOCH")
	if s == "" {
		return "", nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return "", fmt.Errorf("SOURCE_DATE_EPOCH %q: not a number of seconds", s)
	}
	return time.Unix(n, 0).UTC().Format("2006-01-02"), nil
}

// runManpages is vmchamp internal manpages DIR (args: DIR): write the man pages
// into DIR/man1 and DIR/man7 (DIR as /usr/share/man).
func runManpages(_ context.Context, args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: vmchamp internal manpages DIR")
	}
	date, err := manDate()
	if err != nil {
		return err
	}
	pages, err := renderManPages(guide.Pages, date)
	if err != nil {
		return err
	}
	for _, f := range slices.Sorted(maps.Keys(pages)) {
		p := filepath.Join(args[0], filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(pages[f]), 0o644); err != nil {
			return err
		}
	}
	return nil
}
