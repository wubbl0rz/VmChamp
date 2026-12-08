package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// envTestHooks are the VMCHAMP_ variables that non-test code reads or
// names but guide/environment.md leaves out: hooks of the tests and a
// marker of vmchamp's own. Each with why.
var envTestHooks = []string{
	"VMCHAMP_TEST_BRIDGE_LOG_MAX", // the bridge log's rotation size, for the bridge tests
	"VMCHAMP_TEST_CLOCK_EVERY",    // the bridge's clock check interval, for the clock tests
	"VMCHAMP_TEST_RUN",            // labels a test run's images and containers, for their cleanup
	"VMCHAMP_TEST_USER_RUN",       // the run dir of vm machines, for the tests
	"VMCHAMP_MKDISK_TMP",          // the builder's mkdisk work dir, for the bootstrap tests
	"VMCHAMP_GREETED",             // the machine's login greeting: once per session (no setting)
}

// Every VMCHAMP_ variable that the non-test Go code of cmd/ and
// internal/ names is in guide/environment.md, or in envTestHooks: a new
// variable needs its line in the guide.
func TestEnvironmentGuide(t *testing.T) {
	page, err := os.ReadFile(filepath.Join(guideDir, "environment.md"))
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for _, m := range regexp.MustCompile("`(VMCHAMP_[A-Z0-9_]+)").FindAllStringSubmatch(string(page), -1) {
		documented[m[1]] = true
	}
	name := regexp.MustCompile(`\bVMCHAMP_[A-Z0-9_]*[A-Z0-9]\b`)
	found := map[string]string{} // name: a file that names it
	for _, root := range []string{filepath.Join("..", "..", "cmd"), filepath.Join("..", "..", "internal")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, n := range name.FindAllString(string(b), -1) {
				if _, ok := found[n]; !ok {
					found[n] = path
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, need := range []string{"VMCHAMP_DIR", "VMCHAMP_THEME", "VMCHAMP_QEMU"} {
		if _, ok := found[need]; !ok {
			t.Fatalf("the scan found no %s: it reads the wrong files", need)
		}
	}
	for n, path := range found {
		hook := slices.Contains(envTestHooks, n)
		switch {
		case !documented[n] && !hook:
			t.Errorf("%s (%s) is not in guide/environment.md: add its line there (a test hook: to envTestHooks)", n, path)
		case documented[n] && hook:
			t.Errorf("%s is in guide/environment.md and in envTestHooks", n)
		}
	}
	for _, n := range envTestHooks {
		if _, ok := found[n]; !ok {
			t.Errorf("envTestHooks has %s, which no code names any more", n)
		}
	}
	for n := range documented {
		if _, ok := found[n]; !ok {
			t.Errorf("guide/environment.md has %s, which no code names", n)
		}
	}
}
