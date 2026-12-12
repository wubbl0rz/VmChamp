package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/filtertui"
)

// A crash of the filter view keeps its trace in a file of the cache dir;
// the error names the file and where to report it.
func TestTUICrash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VMCHAMP_DIR", dir)
	err := tuiCrash(&filtertui.Crash{Value: "index out of range", Stack: []byte("goroutine 1 [running]:\nfiltertui.startEntry")})
	files, _ := filepath.Glob(filepath.Join(dir, "cache", "crash-*.txt"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	b, _ := os.ReadFile(files[0])
	if !strings.Contains(string(b), "panic: index out of range") || !strings.Contains(string(b), "filtertui.startEntry") {
		t.Errorf("trace file:\n%s", b)
	}
	var c *filtertui.Crash
	if !errors.As(err, &c) || !strings.Contains(err.Error(), files[0]) || !strings.Contains(err.Error(), issuesURL) {
		t.Errorf("error %v", err)
	}

	other := errors.New("other")
	if tuiCrash(other) != other || tuiCrash(nil) != nil {
		t.Errorf("other errors change")
	}
}
