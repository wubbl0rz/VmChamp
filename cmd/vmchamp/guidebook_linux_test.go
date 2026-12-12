package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// help --guide hands the book to man -l -.
func TestShowGuideMan(t *testing.T) {
	dir := t.TempDir()
	fake := "#!/bin/sh\necho \"man $*\"\nexec /bin/cat\n"
	if err := os.WriteFile(filepath.Join(dir, "man"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var out strings.Builder
	if err := showGuide(&out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.HasPrefix(got, "man -l -\n") {
		t.Fatalf("man not run as man -l -: %.200q", got)
	}
	for _, want := range []string{`.TH "VMCHAMP\-GUIDE" 7`, `.TH "VMCHAMP\-START" 1`, `.TH "VMCHAMP\-DISTROS" 7`} {
		if !strings.Contains(got, want) {
			t.Errorf("man got no %s", want)
		}
	}
}

// Without man: the Markdown through $PAGER, else (no less either)
// straight out; no error.
func TestShowGuideNoMan(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PAGER", "")
	var out strings.Builder
	if err := showGuide(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "vmchamp guide:") || !strings.Contains(out.String(), "# vmchamp start") {
		t.Errorf("no Markdown guide: %.200q", out.String())
	}

	dir := t.TempDir()
	mark := filepath.Join(dir, "paged")
	t.Setenv("PAGER", "/bin/cat; : > "+mark)
	out.Reset()
	if err := showGuide(&out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err != nil || !strings.HasPrefix(out.String(), "vmchamp guide:") {
		t.Errorf("not through $PAGER (%v): %.200q", err, out.String())
	}
}
