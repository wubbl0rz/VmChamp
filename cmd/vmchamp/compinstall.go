package main

// vmchamp completion --install and --uninstall: a small loader for each
// shell that runs vmchamp completion <shell> of the vmchamp in PATH when
// the shell loads it, so an upgrade needs no new install. Each file and
// block carries compMarker: only what has it is vmchamp's to replace or
// remove.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// compMarker marks the files and the .zshrc block --install writes;
// compEnd ends the block.
const (
	compMarker = "# vmchamp completion: added by vmchamp completion --install"
	compEnd    = "# vmchamp completion: end"
)

// compLoaders are the files --install writes, by shell. zsh's is an
// fpath file: compinit autoloads it as the body of _vmchamp, which then
// loads the real _vmchamp and runs it (sourced, the script only calls
// compdef: $funcstack[1] is the sourced file).
var compLoaders = map[string]string{
	"bash": compMarker + `
# Loads the completion of the vmchamp in PATH: an upgrade needs nothing.
if type -P vmchamp >/dev/null; then
  eval "$(vmchamp completion bash)"
fi
`,
	"fish": compMarker + `
# Loads the completion of the vmchamp in PATH: an upgrade needs nothing.
if command -q vmchamp
    vmchamp completion fish | source
end
`,
	"zsh": "#compdef vmchamp\n" + compMarker + `
# Loads the completion of the vmchamp in PATH (an upgrade needs nothing),
# then completes.
(( $+commands[vmchamp] )) || return 1
source <(vmchamp completion zsh)
_vmchamp "$@"
`,
}

// zshBlock is what --install puts into .zshrc when no dir of zsh's
// fpath is the user's: it runs compinit if nothing did before (the
// script needs compdef).
const zshBlock = compMarker + `
if (( $+commands[vmchamp] )); then
  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }
  source <(vmchamp completion zsh)
fi
` + compEnd + "\n"

// compShellOrder is the order of the shells in lists.
var compShellOrder = []string{"bash", "fish", "zsh"}

// bashCompletionFiles are where bash-completion's main script may be:
// without it nothing loads the bash loader.
var bashCompletionFiles = []string{
	"/usr/share/bash-completion/bash_completion",
	"/usr/local/share/bash-completion/bash_completion",
	"/opt/homebrew/share/bash-completion/bash_completion",
	"/etc/bash_completion",
}

// zshInfo is what zsh tells of itself (zshProbe): its fpath, and
// whether compinit ran (compdef is there). ok: it answered.
type zshInfo struct {
	fpath   []string
	compdef bool
	ok      bool
	found   bool // a zsh in PATH
}

// zshProbeMark starts zshProbe's lines in zsh's output: what an
// interactive zsh prints before them is not the fpath.
const zshProbeMark = "vmchamp-zsh-probe"

// zshProbe asks an interactive zsh, as the user's config makes it, for
// its fpath; a var for tests.
var zshProbe = func(ctx context.Context) zshInfo {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		return zshInfo{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, zsh, "-ic", "print -r -- "+zshProbeMark+" ${+functions[compdef]}; print -rl -- $fpath")
	cmd.WaitDelay = time.Second // a child of the .zshrc holding the pipe
	out, _ := cmd.Output()
	info := parseZshProbe(string(out))
	info.found = true
	return info
}

// parseZshProbe reads zshProbe's output.
func parseZshProbe(out string) zshInfo {
	var info zshInfo
	for l := range strings.Lines(out) {
		l = strings.TrimRight(l, "\r\n")
		if !info.ok {
			if rest, ok := strings.CutPrefix(l, zshProbeMark+" "); ok {
				info.ok, info.compdef = true, rest == "1"
			}
			continue
		}
		if filepath.IsAbs(l) {
			info.fpath = append(info.fpath, filepath.Clean(l))
		}
	}
	return info
}

// xdgDir is the XDG dir that env names, else home/def.
func xdgDir(env, home, def string) string {
	if v := os.Getenv(env); filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home, def)
}

// bashLoaderPath is where bash-completion looks for the user's
// completion of vmchamp.
func bashLoaderPath(home string) string {
	if v, _, _ := strings.Cut(os.Getenv("BASH_COMPLETION_USER_DIR"), ":"); filepath.IsAbs(v) {
		return filepath.Join(v, "completions", "vmchamp")
	}
	return filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local/share"), "bash-completion", "completions", "vmchamp")
}

// fishLoaderPath is where fish looks for the user's completion of
// vmchamp.
func fishLoaderPath(home string) string {
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", home, ".config"), "fish", "completions", "vmchamp.fish")
}

// zdotdir is zsh's dir of its config files.
func zdotdir(home string) string {
	if v := os.Getenv("ZDOTDIR"); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return home
}

func zshrcPath(home string) string { return filepath.Join(zdotdir(home), ".zshrc") }

// zshKnownDirs are fpath dirs of the user that are common; --uninstall
// and self uninstall look there too, if zsh does not say (any more).
func zshKnownDirs(home string) []string {
	return []string{
		filepath.Join(home, ".zfunc"),
		filepath.Join(home, ".zsh", "completions"),
		filepath.Join(home, ".zsh", "completion"),
		filepath.Join(home, ".zsh", "functions"),
		filepath.Join(zdotdir(home), "completions"),
		filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local/share"), "zsh", "site-functions"),
		filepath.Join(home, ".oh-my-zsh", "custom", "completions"),
		filepath.Join(home, ".oh-my-zsh", "completions"),
	}
}

// below tells whether p lies in dir root (not root itself).
func below(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// userRoot is the dir of the user's own that dir lies in: the home
// or ZDOTDIR; "" for none.
func userRoot(dir, home string) string {
	if below(dir, home) {
		return home
	}
	if z := zdotdir(home); z != home && below(dir, z) {
		return z
	}
	return ""
}

// zshInstallDir is the dir of fpath the zsh loader goes into: the first
// that is the user's (in the home or ZDOTDIR) and writable, and not a
// cache or a plugin's (in a git checkout, a plugins dir), which another
// program owns. "" for none.
func zshInstallDir(home string, fpath []string) string {
	cache := xdgDir("XDG_CACHE_HOME", home, ".cache")
	for _, d := range fpath {
		root := userRoot(d, home)
		if root == "" || d == cache || below(d, cache) || slices.Contains(strings.Split(d, string(filepath.Separator)), "plugins") {
			continue
		}
		if inGitCheckout(d, root) {
			continue
		}
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() || !dirWritable(d) {
			continue
		}
		return d
	}
	return ""
}

// inGitCheckout tells whether dir or a dir above it, below root, has a
// .git.
func inGitCheckout(dir, root string) bool {
	for d := dir; below(d, root); d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
	}
	return false
}

// dirWritable tells whether a file can be made in dir.
func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".vmchamp-probe-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// hasLine tells whether text has the line l.
func hasLine(text, l string) bool {
	for x := range strings.Lines(text) {
		if strings.TrimRight(x, "\r\n") == l {
			return true
		}
	}
	return false
}

// ownFile reads path: whether it is there and whether it is vmchamp's
// (has compMarker).
func ownFile(path string) (exists, ours bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, hasLine(string(b), compMarker), nil
}

// compItem is a completion --install made: a loader file, or the
// block in .zshrc (block). manual: a block in a .zshrc that is a link,
// which vmchamp does not write through: the user removes it.
type compItem struct {
	shell  string
	path   string
	block  bool
	manual string // the link's target, for a manual block
}

// describe names it for lists.
func (c compItem) describe(home string) string {
	if c.block {
		return "the vmchamp lines in " + tildeHome(c.path, home)
	}
	return tildeHome(c.path, home)
}

// remove removes it: the file, or the block (the rest of the .zshrc as
// it was; the file goes if nothing else is in it).
func (c compItem) remove() error {
	if !c.block {
		err := os.Remove(c.path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if c.manual != "" {
		return fmt.Errorf("%s is a link to %s: remove the vmchamp lines there yourself", c.path, c.manual)
	}
	fi, err := os.Lstat(c.path)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		return err
	}
	out, found, err := zshrcWithoutBlock(string(b))
	if err != nil || !found {
		return err
	}
	if out == "" {
		return os.Remove(c.path)
	}
	return fsutil.WriteFile(c.path, []byte(out), fi.Mode().Perm())
}

// findCompletions finds what --install made for shell: zsh's loader in
// the dirs of its fpath (info) and the known ones, and the block in
// .zshrc.
func findCompletions(home, shell string, info zshInfo) ([]compItem, error) {
	var items []compItem
	file := func(p string) error {
		_, ours, err := ownFile(p)
		if err == nil && ours && !slices.ContainsFunc(items, func(c compItem) bool { return c.path == p }) {
			items = append(items, compItem{shell: shell, path: p})
		}
		return err
	}
	switch shell {
	case "bash":
		return items, file(bashLoaderPath(home))
	case "fish":
		return items, file(fishLoaderPath(home))
	}
	for _, d := range append(slices.Clone(info.fpath), zshKnownDirs(home)...) {
		if userRoot(d, home) == "" {
			continue
		}
		if err := file(filepath.Join(d, "_vmchamp")); err != nil && !errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
	}
	rc := zshrcPath(home)
	b, err := os.ReadFile(rc)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if hasLine(string(b), compMarker) {
		it := compItem{shell: shell, path: rc, block: true}
		if fi, err := os.Lstat(rc); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			it.manual, _ = filepath.EvalSymlinks(rc)
		}
		items = append(items, it)
	}
	return items, nil
}

// allCompletions finds what --install made for each shell (self
// uninstall).
func allCompletions(ctx context.Context, home string) []compItem {
	var all []compItem
	for _, sh := range compShellOrder {
		var info zshInfo
		if sh == "zsh" {
			info = zshProbe(ctx)
		}
		items, _ := findCompletions(home, sh, info)
		all = append(all, items...)
	}
	return all
}

// writeLoader writes content to path, unless a file not vmchamp's is
// there: installed, updated (an older loader) or already.
func writeLoader(path, content string) (string, error) {
	exists, ours, err := ownFile(path)
	if err != nil {
		return "", err
	}
	if exists && !ours {
		return "", fmt.Errorf("%s is there and not vmchamp's: not replacing it (remove it first to install the completion there)", path)
	}
	if exists {
		if b, _ := os.ReadFile(path); string(b) == content {
			return "already", nil
		}
	}
	if err := fsutil.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	if exists {
		return "updated", nil
	}
	return "installed", nil
}

// detectShell is the shell of $SHELL, if completion knows it.
func detectShell() (string, error) {
	sh := os.Getenv("SHELL")
	if _, ok := compShells[filepath.Base(sh)]; ok && sh != "" {
		return filepath.Base(sh), nil
	}
	shells := strings.Join(compShellOrder, ", ")
	if sh == "" {
		return "", fmt.Errorf("which shell? $SHELL is not set: name one of %s", shells)
	}
	return "", fmt.Errorf("which shell? $SHELL is %s, not one of %s: name the shell", sh, shells)
}

// compInstall is completion --install: shell's loader, or for zsh the
// block in .zshrc.
func compInstall(ctx context.Context, w io.Writer, home, shell string) error {
	var info zshInfo
	if shell == "zsh" {
		info = zshProbe(ctx)
		items, err := findCompletions(home, shell, info)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			for _, it := range items {
				if it.block {
					fmt.Fprintf(w, "already installed: %s\n", tildeHome(it.path, home))
					continue
				}
				if err := reportLoader(w, home, shell, it.path, ""); err != nil {
					return err
				}
			}
			return nil
		}
		var why string
		switch {
		case !info.found:
			why = "no zsh in PATH to ask for its fpath"
		case !info.ok:
			why = "zsh did not tell its fpath"
		case !info.compdef:
			why = "nothing in your zsh config runs compinit"
		default:
			if d := zshInstallDir(home, info.fpath); d != "" {
				return reportLoader(w, home, shell, filepath.Join(d, "_vmchamp"), "a dir of zsh's fpath")
			}
			why = "no dir of zsh's fpath is yours"
		}
		return zshrcInstall(w, home, why)
	}
	path := bashLoaderPath(home)
	if shell == "fish" {
		path = fishLoaderPath(home)
	}
	if err := reportLoader(w, home, shell, path, ""); err != nil {
		return err
	}
	if shell == "bash" && !slices.ContainsFunc(bashCompletionFiles, func(f string) bool { _, err := os.Stat(f); return err == nil }) {
		ui.Problem(w, ui.KindWarning, "bash-completion is not installed, and only it loads that file: install it, or put this in ~/.bashrc instead", "source <(vmchamp completion bash)")
	}
	return nil
}

// reportLoader writes shell's loader to path and says so; where: an
// aside on where that is.
func reportLoader(w io.Writer, home, shell, path, where string) error {
	how, err := writeLoader(path, compLoaders[shell])
	if err != nil {
		return err
	}
	if how == "already" {
		fmt.Fprintf(w, "already installed: %s\n", tildeHome(path, home))
		return nil
	}
	aside := "a new " + shell + " loads it"
	if where != "" {
		aside = where + "; " + aside
	}
	fmt.Fprintf(w, "%s the %s completion in %s%s\n", how, shell, tildeHome(path, home), ui.Aside(aside))
	return nil
}

// zshrcInstall adds zshBlock to .zshrc, why: why not as a file in the
// fpath. A .zshrc that is a link (a dotfiles repo) or not writable it
// leaves: it prints the lines to add.
func zshrcInstall(w io.Writer, home, why string) error {
	rc := zshrcPath(home)
	byHand := func(what string) error {
		ui.Problem(w, ui.KindNote, what+"; add these lines at its end yourself:", "")
		for l := range strings.Lines(zshBlock) {
			fmt.Fprint(w, "    "+l)
		}
		return nil
	}
	fi, err := os.Lstat(rc)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := fsutil.WriteFile(rc, []byte(zshBlock), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(w, "created %s with the zsh completion%s\n", tildeHome(rc, home), ui.Aside(why+"; a new zsh loads it"))
		return nil
	case err != nil:
		return err
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := filepath.EvalSymlinks(rc)
		if err != nil {
			target, _ = os.Readlink(rc)
		}
		return byHand(fmt.Sprintf("%s is a link to %s, vmchamp does not write through it", tildeHome(rc, home), tildeHome(target, home)))
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%s is not a file", rc)
	}
	if f, err := os.OpenFile(rc, os.O_WRONLY, 0); err != nil {
		return byHand(tildeHome(rc, home) + " is not writable")
	} else {
		f.Close()
	}
	b, err := os.ReadFile(rc)
	if err != nil {
		return err
	}
	out, line, stop := zshrcWithBlock(string(b))
	if err := fsutil.WriteFile(rc, []byte(out), fi.Mode().Perm()); err != nil {
		return err
	}
	where := "the end of " + tildeHome(rc, home)
	if line > 0 {
		where = fmt.Sprintf("%s, before line %d (%s), after which zsh reads no more", tildeHome(rc, home), line, stop)
	}
	fmt.Fprintf(w, "added the zsh completion to %s%s\n", where, ui.Aside(why+"; a new zsh loads it"))
	return nil
}

// zshrcWithBlock is text with zshBlock at its end, after a blank line;
// or before its first line after which zsh reads no more (zshStops),
// then with a blank line after it: line (from 1) and stop, that line.
// zshrcWithoutBlock undoes it.
func zshrcWithBlock(text string) (out string, line int, stop string) {
	off := 0
	n := 0
	for l := range strings.Lines(text) {
		n++
		if zshStops(l) {
			return text[:off] + zshBlock + "\n" + text[off:], n, strings.TrimSpace(l)
		}
		off += len(l)
	}
	if text == "" {
		return zshBlock, 0, ""
	}
	return text + "\n" + zshBlock, 0, ""
}

// zshStops tells whether zsh reads no line of .zshrc after l: a line
// of the top level (not indented) that is return, exit or exec with a
// command (exec with redirections only goes on). A condition before it
// (… && exec tmux) leaves the lines after it to the shells that go on.
func zshStops(l string) bool {
	if l == "" || l[0] == ' ' || l[0] == '\t' {
		return false
	}
	f := strings.Fields(l)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "return", "exit", "return;", "exit;":
		return true
	case "exec":
		if len(f) < 2 {
			return false
		}
		a := strings.TrimLeft(f[1], "0123456789")
		return a != "" && !strings.ContainsAny(a[:1], "<>&{#;|")
	}
	return false
}

// zshrcWithoutBlock is text without vmchamp's block and the blank line
// zshrcWithBlock added with it; found: there was one.
func zshrcWithoutBlock(text string) (out string, found bool, err error) {
	start, off := -1, 0
	for l := range strings.Lines(text) {
		t := strings.TrimRight(l, "\r\n")
		switch {
		case start < 0 && t == compMarker:
			start = off
		case start >= 0 && t == compEnd:
			before, after := text[:start], text[off+len(l):]
			if after == "" {
				before = strings.TrimSuffix(before, "\n")
			} else {
				after = strings.TrimPrefix(after, "\n")
			}
			return before + after, true, nil
		}
		off += len(l)
	}
	if start >= 0 {
		return text, false, fmt.Errorf("vmchamp's lines in .zshrc have no line %q at their end: remove them yourself", compEnd)
	}
	return text, false, nil
}

// compUninstall is completion --uninstall: what --install made for
// shell.
func compUninstall(ctx context.Context, w io.Writer, home, shell string) error {
	var info zshInfo
	if shell == "zsh" {
		info = zshProbe(ctx)
	}
	items, err := findCompletions(home, shell, info)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Fprintf(w, "not installed: the %s completion\n", shell)
		return nil
	}
	for _, it := range items {
		if it.manual != "" {
			ui.Problem(w, ui.KindNote, fmt.Sprintf("%s is a link to %s, vmchamp does not write through it; remove the vmchamp lines there yourself (from %q to %q)", tildeHome(it.path, home), tildeHome(it.manual, home), compMarker, compEnd), "")
			continue
		}
		if err := it.remove(); err != nil {
			return err
		}
		what := tildeHome(it.path, home)
		if it.block {
			what = "the vmchamp lines from " + what
		}
		fmt.Fprintf(w, "removed %s%s\n", what, ui.Aside("the "+shell+" completion"))
	}
	return nil
}
