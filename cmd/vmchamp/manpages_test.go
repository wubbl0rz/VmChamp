package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/guide"
)

// Every guide page has its man page and every man page its guide page:
// README vmchamp(1), a command vmchamp-COMMAND(1), a topic
// vmchamp-TOPIC(7). The embedded guide is the guide folder.
func TestManPagesCoverGuide(t *testing.T) {
	pages, err := renderManPages(guide.Pages, "")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(guideDir)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, e := range entries {
		n, ok := strings.CutSuffix(e.Name(), ".md")
		switch {
		case !ok:
			continue
		case n == "README":
			want = append(want, "man1/vmchamp.1")
		case slices.Contains(guideTopics, n):
			want = append(want, "man7/vmchamp-"+n+".7")
		default:
			want = append(want, "man1/vmchamp-"+n+".1")
		}
		b, err := os.ReadFile(filepath.Join(guideDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if emb, err := guide.Pages.ReadFile(e.Name()); err != nil || !bytes.Equal(emb, b) {
			t.Errorf("guide/%s: the embedded page differs (%v)", e.Name(), err)
		}
	}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(pages)); !slices.Equal(got, want) {
		t.Errorf("man pages %q, want %q", got, want)
	}
	for _, d := range allDocs() {
		if _, ok := pages["man1/vmchamp-"+d.name+".1"]; !ok {
			t.Errorf("command %s has no man page", d.name)
		}
	}
	// vmchamp(1) names every page, every page vmchamp(1).
	for f, text := range pages {
		see := text[strings.Index(text, ".SH SEE ALSO\n"):]
		if f == "man1/vmchamp.1" {
			for g := range pages {
				name := strings.TrimSuffix(filepath.Base(g), filepath.Ext(g))
				if g != f && !strings.Contains(see, ".BR "+strings.ReplaceAll(name, "-", `\-`)+" (") {
					t.Errorf("vmchamp(1) SEE ALSO lacks %s", name)
				}
			}
		} else if !strings.Contains(see, ".BR vmchamp (1)") {
			t.Errorf("%s: SEE ALSO lacks vmchamp(1)", f)
		}
	}
}

// A command's page: its usage in SYNOPSIS (not in the help block any
// more), its subcommands as sections, the date given.
func TestManPageCommand(t *testing.T) {
	pages, err := renderManPages(guide.Pages, "2026-12-09")
	if err != nil {
		t.Fatal(err)
	}
	self := pages["man1/vmchamp-self.1"]
	d, _ := findDoc("self")
	for _, want := range []string{
		`.TH "VMCHAMP\-SELF" 1 "2026\-12\-09" "vmchamp `,
		".SH NAME\nvmchamp\\-self \\- " + strings.ReplaceAll(d.summary, "-", `\-`) + "\n",
		".SH SYNOPSIS\n.nf\n\\fBvmchamp self\\fR COMMAND [options]\n.fi\n",
		".SH\nVMCHAMP SELF STATUS\n",
		".SH\nVMCHAMP SELF CONFIG EDIT\n",
		".BR vmchamp\\-environment (7)",
	} {
		if !strings.Contains(self, want) {
			t.Errorf("vmchamp-self(1) lacks %q", want)
		}
	}
	desc := self[strings.Index(self, ".SH DESCRIPTION"):]
	if strings.Contains(desc[:strings.Index(desc, ".SH\n")], "Usage: vmchamp self COMMAND") {
		t.Error("vmchamp-self(1): the usage line is still in DESCRIPTION")
	}
	filter := pages["man1/vmchamp-filter.1"]
	if !strings.Contains(filter, "\\fBvmchamp filter\\fR [\\-\\-verbose] [NAME | DIR]\n\\fBvmchamp filter\\fR COMMAND [options] [NAME | DIR] ...\n") {
		t.Errorf("vmchamp-filter(1): two usage lines in SYNOPSIS:\n%s", filter[:min(len(filter), 600)])
	}
}

// The same binary writes the same pages: the date comes from
// SOURCE_DATE_EPOCH, else there is none.
func TestManPagesDeterministic(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	t.Setenv("SOURCE_DATE_EPOCH", "1765280000")
	for _, d := range []string{dir1, dir2} {
		if err := runManpages(t.Context(), []string{d}); err != nil {
			t.Fatal(err)
		}
	}
	files := func(dir string) map[string]string {
		out := map[string]string{}
		err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			out[strings.TrimPrefix(p, dir)] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	a, b := files(dir1), files(dir2)
	if len(a) < 20 || !maps.Equal(a, b) {
		t.Errorf("two runs differ, or too few pages (%d)", len(a))
	}
	if !strings.Contains(a["/man1/vmchamp.1"], `.TH "VMCHAMP" 1 "2025\-12\-09"`) {
		t.Errorf("vmchamp.1 not dated by SOURCE_DATE_EPOCH:\n%.200s", a["/man1/vmchamp.1"])
	}
	t.Setenv("SOURCE_DATE_EPOCH", "")
	pages, err := renderManPages(guide.Pages, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pages["man1/vmchamp.1"], `.TH "VMCHAMP" 1 "" "vmchamp `) {
		t.Errorf("vmchamp.1 without SOURCE_DATE_EPOCH: a date")
	}
	t.Setenv("SOURCE_DATE_EPOCH", "soon")
	if err := runManpages(t.Context(), []string{t.TempDir()}); err == nil {
		t.Error("SOURCE_DATE_EPOCH=soon: no error")
	}
	for _, args := range [][]string{nil, {"a", "b"}, {"--help"}} {
		if err := runManpages(t.Context(), args); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// man --warnings (groff) finds nothing to warn about in any page.
func TestManPagesLint(t *testing.T) {
	for _, tool := range []string{"man", "groff"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s installed: the pages are not checked with man --warnings", tool)
		}
	}
	dir := t.TempDir()
	if err := runManpages(t.Context(), []string{dir}); err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "man*", "*"))
	if len(paths) < 20 {
		t.Fatalf("only %d pages", len(paths))
	}
	for _, p := range paths {
		cmd := exec.Command("man", "--warnings", "-l", p)
		cmd.Env = append(os.Environ(), "MANWIDTH=80", "MANPAGER=cat", "PAGER=cat", "LC_ALL=C.UTF-8")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || stderr.Len() > 0 {
			t.Errorf("man --warnings -l %s: %v\n%s", filepath.Base(p), err, stderr.String())
		}
		if len(out) < 200 {
			t.Errorf("%s: renders to %d bytes", filepath.Base(p), len(out))
		}
	}
}
