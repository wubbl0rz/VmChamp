package hostproc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every program that vmchamp starts in a session of its own, to outlive
// the command, is started after InheritNothing.
func TestDetachedInheritNothing(t *testing.T) {
	n := 0
	for _, dir := range []string{"../engine", "../../cmd/vmchamp"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(files), err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			_, rest, ok := strings.Cut(string(b), ".SysProcAttr = ")
			for ; ok; _, rest, ok = strings.Cut(rest, ".SysProcAttr = ") {
				attr, after, _ := strings.Cut(rest, "\n")
				if !strings.Contains(attr, "Setsid: true") && attr != "detachedProc()" {
					continue
				}
				n++
				// startViewer calls it itself.
				before, _, _ := strings.Cut(after, "Start()")
				if !strings.Contains(before, "hostproc.InheritNothing()") && !strings.Contains(before, "startViewer(") {
					t.Errorf("%s: a detached start without hostproc.InheritNothing:\n%s", f, before)
				}
			}
		}
	}
	if n < 10 {
		t.Errorf("found %d detached starts, want 10 or more: does the test still see them?", n)
	}
}
