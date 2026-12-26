package main

// vmchamp export writes what vmchamp fork would send into a file (package
// fork, file.go), for a host that is not there yet; vmchamp import
// (import.go) reads it.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func exportFlags() (fl *flag.FlagSet, out *string, noDir *bool, machine *string) {
	fl = newFlags("export")
	out = fl.String("output", "", "write to `FILE`, or into that directory")
	fl.StringVar(out, "o", "", "")
	noDir = fl.Bool("no-dir", false, "leave the project directory out")
	return fl, out, noDir, machineFlag(fl)
}

// exportCmd is "vmchamp export [-m NAME|DIR] [-o FILE] [--no-dir]".
func exportCmd(ctx context.Context, args []string) error {
	fl, out, noDir, machine := exportFlags()
	noArgs(ctx, "export", parseInterspersed(fl, args))
	p, err := forkProject(ctx, *machine)
	if err != nil {
		return err
	}
	if p.Dir == "" && *noDir {
		commandError("export", "--no-dir: a scratch machine has no directory")
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err := forkStopped(os.Stdout, p, m, err); err != nil {
		return err
	}
	path, err := exportPath(p, *out, time.Now())
	if err != nil {
		return err
	}
	src, err := forkSource(p, filepath.Base(p.Dir), *noDir)
	if err != nil {
		return err
	}
	src.file = true
	src.m.Made = time.Now().UTC().Format(time.RFC3339)
	if !*noDir {
		src.git = gitPending(ctx, p)
	}
	src.show(os.Stdout, tildePath(path))

	start, total := time.Now(), src.bytes()
	task := ui.NewTask(p.Name, start)
	task.Phase("exporting")
	size, err := fork.WriteFile(ctx, path, src.m, src.trees, func(n int64) {
		task.Detail(ui.Bytes(n) + " of " + ui.Bytes(total))
	})
	task.Stop()
	if errors.Is(err, os.ErrExist) {
		return exportThere(path)
	}
	if err != nil {
		return err
	}
	fmt.Println("exported " + p.Name + " to " + tildePath(path) + ui.Aside(ui.Bytes(size)+" in "+ui.Dur(time.Since(start))))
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
	ui.Hint(os.Stdout, "%s sets the project up on another host", ui.Cyan("vmchamp import "+shellWord(filepath.Base(path))))
	return nil
}

// exportComplete completes the last of words after vmchamp export: -m's
// machine, -o's path or an option.
func exportComplete(ctx context.Context, w io.Writer, words []string) {
	words, _, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	switch {
	case len(prev) > 0 && (prev[len(prev)-1] == "-o" || prev[len(prev)-1] == "--output"), strings.HasPrefix(cur, "--output="):
		writeCands(w, pathCands(compKeyFiles), cur)
	case strings.HasPrefix(cur, "-"):
		fl, _, _, _ := exportFlags()
		writeCands(w, flagCands(fl, prev), cur)
	}
}

// flagCands are fl's options as candidates, without those in prev.
func flagCands(fl *flag.FlagSet, prev []string) []cand {
	var cs []cand
	fl.VisitAll(func(f *flag.Flag) {
		if f.Usage != "" && !slices.Contains(prev, "--"+f.Name) {
			_, usage := flag.UnquoteUsage(f)
			cs = append(cs, cand{"--" + f.Name, usage})
		}
	})
	return append(cs, cand{"--help", "show help"})
}

func exportThere(path string) error {
	return fmt.Errorf("%s is there already, and export replaces no file: %s", tildePath(path), ui.Cyan("vmchamp export -o FILE"))
}

// exportPath is the file an export of p goes to: out (-o; in it, if it is a
// directory), else NAME-DATE.vmchamp in the current directory, or beside the
// project directory if that is in it. Never in what a machine of p writes:
// the machine could read the file, and it would be part of the export.
func exportPath(p *project.Project, out string, now time.Time) (string, error) {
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
	switch {
	case out == "":
		dir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if p.Dir != "" && in(dir) != "" {
			dir = filepath.Dir(p.Dir)
		}
		path = filepath.Join(dir, name)
	case isDir(out) || strings.HasSuffix(out, "/"):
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
		return "", fmt.Errorf("%s lies in %s, where the machine reads and writes: %s", tildePath(path), tildePath(t), ui.Cyan("vmchamp export -o FILE")+" · elsewhere")
	}
	if exists(path) {
		return "", exportThere(path)
	}
	return path, nil
}
