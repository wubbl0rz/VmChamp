package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/filtertui"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// issuesURL is where a bug is reported.
const issuesURL = "https://github.com/wubbl0rz/VmChamp/issues"

// tuiCrash is err of a full-screen view; a crash of it (a bug) has its
// trace kept in a file of the cache dir, and the error says where and
// where to report it. Other errors pass as they are.
func tuiCrash(err error) error {
	var c *filtertui.Crash
	if !errors.As(err, &c) {
		return err
	}
	text := fmt.Sprintf("vmchamp %s\nvmchamp %s\n\npanic: %v\n\n%s", version.String(), strings.Join(os.Args[1:], " "), c.Value, c.Stack)
	path, werr := writeCrash(text, time.Now())
	if werr != nil {
		// No file: the trace goes to the terminal instead.
		fmt.Fprint(os.Stderr, text)
		return fmt.Errorf("%w · a bug in vmchamp, the trace is above: please report it at %s", c, issuesURL)
	}
	return fmt.Errorf("%w · a bug in vmchamp, the trace is in %s: please report it at %s", c, path, issuesURL)
}

// writeCrash writes the trace text to crash-TIME.txt in the cache dir.
func writeCrash(text string, at time.Time) (string, error) {
	dir, err := project.CacheDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "crash-"+at.Format("20060102-150405")+".txt")
	return path, os.WriteFile(path, []byte(text), 0o600)
}
