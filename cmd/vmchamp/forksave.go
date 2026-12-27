package main

// vmchamp fork --save writes what fork would send to a host into a file
// (package fork, file.go), for a host that is not there yet; fork --from
// (forkfrom.go) reads it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// forkSave is "vmchamp fork [-m NAME|DIR] --save FILE [--no-dir]".
func forkSave(ctx context.Context, o *forkOpts) error {
	p, err := forkProject(ctx, *o.machine)
	if err != nil {
		return err
	}
	if p.Dir == "" && o.noDir {
		commandError("fork", "--no-dir: a scratch machine has no directory")
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err := forkStopped(os.Stdout, p, m, err); err != nil {
		return err
	}
	path, err := forkFilePath(p, o.save, time.Now())
	if err != nil {
		return err
	}
	src, err := forkSource(p, filepath.Base(p.Dir), o.noDir)
	if err != nil {
		return err
	}
	src.file = true
	src.m.Made = time.Now().UTC().Format(time.RFC3339)
	if !o.noDir {
		src.git = gitPending(ctx, p)
	}
	src.show(os.Stdout, tildePath(path))

	start, total := time.Now(), src.bytes()
	task := ui.NewTask(p.Name, start)
	task.Phase("writing the file")
	size, err := fork.WriteFile(ctx, path, src.m, src.trees, func(n int64) {
		task.Detail(ui.Bytes(n) + " of " + ui.Bytes(total))
	})
	task.Stop()
	if errors.Is(err, os.ErrExist) {
		return forkFileThere(path)
	}
	if err != nil {
		return err
	}
	fmt.Println("forked " + p.Name + " into " + tildePath(path) + ui.Aside(ui.Bytes(size)+" in "+ui.Dur(time.Since(start))))
	what := "not encrypted"
	if src.m.Part(fork.PartHome) != nil {
		what += ", with the ssh keys, tokens and shell history of the home"
	}
	// A filesystem without modes (a USB stick's FAT) keeps no 0600.
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		what += ", and other users of this host can read it there"
	} else {
		what += ": only you can read it here, keep it that way"
	}
	ui.Warn(os.Stdout, "the file is %s", what)
	ui.Hint(os.Stdout, "%s sets the project up on another host", ui.Cyan("vmchamp fork --from "+shellWord(filepath.Base(path))))
	return nil
}

func forkFileThere(path string) error {
	return fmt.Errorf("%s is there already, and fork replaces no file: name another one", tildePath(path))
}

// forkFilePath is the file --save names: out, or NAME-DATE.vmchamp in it if
// it is a directory. Never in what a machine of p writes: the machine could
// read the file, and it would be part of itself.
func forkFilePath(p *project.Project, out string, now time.Time) (string, error) {
	name := p.Name + "-" + now.Format(time.DateOnly) + fork.FileExt
	trees := []string{}
	if p.Dir != "" {
		trees = append(trees, p.Dir)
	}
	if home, err := p.HomeDir(); err == nil {
		trees = append(trees, home)
	}
	in := func(dir string) string {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return ""
		}
		for _, t := range trees {
			if rt, err := filepath.EvalSymlinks(t); err == nil && project.Within(real, rt) {
				return t
			}
		}
		return ""
	}
	path := out
	if isDir(out) || strings.HasSuffix(out, "/") {
		path = filepath.Join(out, name)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if !isDir(dir) {
		return "", fmt.Errorf("no directory %s to put %s in", tildePath(dir), filepath.Base(path))
	}
	if t := in(dir); t != "" {
		return "", fmt.Errorf("%s lies in %s, where the machine reads and writes: name a file elsewhere", tildePath(path), tildePath(t))
	}
	if exists(path) {
		return "", forkFileThere(path)
	}
	return path, nil
}
