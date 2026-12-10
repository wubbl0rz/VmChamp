package main

// vmchamp completion --install and --uninstall: a small loader per shell
// runs "vmchamp completion <shell>" of the vmchamp in PATH, so upgrades
// need no reinstall. Only files and blocks carrying compMarker are ours to
// replace or remove.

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

// compMarker marks the files --install writes; zshrcMark ends the one
// line it adds to .zshrc.
const (
	compMarker = "# vmchamp completion: added by vmchamp completion --install"
	zshrcMark  = "# vmchamp completion --install"
)

// compLoaders are the files --install writes, by shell. zsh's is an fpath
// file that compinit autoloads as the body of _vmchamp; it then loads and
// runs the real _vmchamp (sourced, the script only calls compdef, since
// $funcstack[1] is the sourced file).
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

// zshSource is the file .zshrc's one line sources when no fpath dir
// belongs to the user; it runs compinit if nothing did yet (the script
// needs compdef).
const zshSource = compMarker + `
if (( $+commands[vmchamp] )); then
  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }
  source <(vmchamp completion zsh)
fi
`

// zshSourcePath is where zshSource goes.
func zshSourcePath(home string) string {
	return filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local/share"), "vmchamp", "completion.zsh")
}

// zshrcLine is the one line --install adds to .zshrc: it sources
// zshSourcePath, marked by zshrcMark at its end.
func zshrcLine(home string) string {
	q := "'" + strings.ReplaceAll(zshSourcePath(home), "'", `'\''`) + "'"
	return "[[ -r " + q + " ]] && source " + q + "  " + zshrcMark + "\n"
}

// isZshrcLine tells whether l is the line --install added.
func isZshrcLine(l string) bool {
	return strings.HasSuffix(strings.TrimRight(l, " \t\r\n"), " "+zshrcMark)
}

func hasZshrcLine(text string) bool {
	for l := range strings.Lines(text) {
		if isZshrcLine(l) {
			return true
		}
	}
	return false
}

var compShellOrder = []string{"bash", "fish", "zsh"}

// bashCompletionFiles are where bash-completion's main script may live;
// without it nothing loads the bash loader.
var bashCompletionFiles = []string{
	"/usr/share/bash-completion/bash_completion",
	"/usr/local/share/bash-completion/bash_completion",
	"/opt/homebrew/share/bash-completion/bash_completion",
	"/etc/bash_completion",
}

// zshInfo is what zshProbe learns; ok means zsh answered.
type zshInfo struct {
	fpath   []string
	compdef bool
	ok      bool
	found   bool // a zsh in PATH
}

// zshProbeMark separates the probe's lines from whatever an interactive
// zsh prints first.
const zshProbeMark = "vmchamp-zsh-probe"

// zshProbe asks an interactive zsh (with the user's config) for its fpath;
// a var for tests.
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

// xdgDir is the directory env names, else home/def.
func xdgDir(env, home, def string) string {
	if v := os.Getenv(env); filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home, def)
}

func bashLoaderPath(home string) string {
	if v, _, _ := strings.Cut(os.Getenv("BASH_COMPLETION_USER_DIR"), ":"); filepath.IsAbs(v) {
		return filepath.Join(v, "completions", "vmchamp")
	}
	return filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local/share"), "bash-completion", "completions", "vmchamp")
}

func fishLoaderPath(home string) string {
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", home, ".config"), "fish", "completions", "vmchamp.fish")
}

func zdotdir(home string) string {
	if v := os.Getenv("ZDOTDIR"); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return home
}

func zshrcPath(home string) string { return filepath.Join(zdotdir(home), ".zshrc") }

// zshKnownDirs are common user fpath dirs; --uninstall and self uninstall
// also look there in case zsh no longer lists them.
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

// below tells whether p lies inside root (not root itself).
func below(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// userRoot is the home or ZDOTDIR that dir lies in; "" for neither.
func userRoot(dir, home string) string {
	if below(dir, home) {
		return home
	}
	if z := zdotdir(home); z != home && below(dir, z) {
		return z
	}
	return ""
}

// zshInstallDir is the first fpath dir that is the user's (in the home or
// ZDOTDIR), writable, and not owned by another program (a cache, a git
// checkout, a plugins dir). "" for none.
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

func inGitCheckout(dir, root string) bool {
	for d := dir; below(d, root); d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
	}
	return false
}

func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".vmchamp-probe-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

func hasLine(text, l string) bool {
	for x := range strings.Lines(text) {
		if strings.TrimRight(x, "\r\n") == l {
			return true
		}
	}
	return false
}

// ownFile tells whether path exists and is ours (has compMarker).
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

// compItem is something --install made: a loader file or the .zshrc
// line (block). manual: the line sits in a symlinked .zshrc, which vmchamp
// does not write through, so the user must remove it.
type compItem struct {
	shell  string
	path   string
	block  bool
	manual string // the link's target, for a manual block
}

func (c compItem) describe(home string) string {
	if c.block {
		return "the vmchamp line in " + tildeHome(c.path, home)
	}
	return tildeHome(c.path, home)
}

// remove deletes the file, or the line from .zshrc (deleting the file if
// nothing else is left).
func (c compItem) remove() error {
	if !c.block {
		err := os.Remove(c.path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if c.manual != "" {
		return fmt.Errorf("%s is a link to %s: remove the vmchamp line there yourself", c.path, c.manual)
	}
	fi, err := os.Lstat(c.path)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		return err
	}
	out, found := zshrcWithoutLine(string(b))
	if !found {
		return nil
	}
	if out == "" {
		return os.Remove(c.path)
	}
	return fsutil.WriteFile(c.path, []byte(out), fi.Mode().Perm())
}

// findCompletions finds what --install made for shell: zsh loaders in the
// fpath (info) and known dirs, the .zshrc line and the file it sources.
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
	if hasZshrcLine(string(b)) {
		it := compItem{shell: shell, path: rc, block: true}
		if fi, err := os.Lstat(rc); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			it.manual, _ = filepath.EvalSymlinks(rc)
		}
		items = append(items, it)
	}
	return items, file(zshSourcePath(home))
}

// allCompletions finds what --install made for every shell (self uninstall).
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

// writeLoader writes content to path unless a foreign file is there; it
// returns installed, updated or already.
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

// compInstall installs shell's loader, or for zsh possibly the .zshrc line.
func compInstall(ctx context.Context, w io.Writer, home, shell string) error {
	var info zshInfo
	if shell == "zsh" {
		info = zshProbe(ctx)
		items, err := findCompletions(home, shell, info)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(items, func(c compItem) bool { return c.block }) {
			// The line is there: (re)write the file it sources.
			src := zshSourcePath(home)
			for _, it := range items {
				if it.block || it.path == src {
					continue
				}
				if err := reportLoader(w, home, shell, it.path, ""); err != nil {
					return err
				}
			}
			if _, err := writeLoader(src, zshSource); err != nil {
				return err
			}
			fmt.Fprintf(w, "already installed: %s\n", tildeHome(zshrcPath(home), home))
			return nil
		}
		if slices.ContainsFunc(items, func(c compItem) bool { return c.path != zshSourcePath(home) }) {
			for _, it := range items {
				if it.path == zshSourcePath(home) {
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

// reportLoader writes shell's loader to path and reports it; where is an
// aside on the location.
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

// zshrcInstall writes zshSource to its file and adds zshrcLine to
// .zshrc; why says why not an fpath file. A symlinked (dotfiles repo) or
// unwritable .zshrc is left alone and the line to add is printed instead.
func zshrcInstall(w io.Writer, home, why string) error {
	rc := zshrcPath(home)
	if _, err := writeLoader(zshSourcePath(home), zshSource); err != nil {
		return err
	}
	line := zshrcLine(home)
	byHand := func(what string) error {
		ui.Problem(w, ui.KindNote, what+"; add this line at its end yourself:", "")
		fmt.Fprint(w, "    "+line)
		return nil
	}
	fi, err := os.Lstat(rc)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := fsutil.WriteFile(rc, []byte(line), 0o644); err != nil {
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
	out, n, stop := zshrcWithLine(string(b), line)
	if err := fsutil.WriteFile(rc, []byte(out), fi.Mode().Perm()); err != nil {
		return err
	}
	where := "the end of " + tildeHome(rc, home)
	if n > 0 {
		where = fmt.Sprintf("%s, before line %d (%s), after which zsh reads no more", tildeHome(rc, home), n, stop)
	}
	fmt.Fprintf(w, "added the zsh completion to %s%s\n", where, ui.Aside(why+"; a new zsh loads it"))
	return nil
}

// zshrcWithLine appends add after a blank line, or inserts it before the
// first line after which zsh reads no more (zshStops), reported as n
// (from 1) and stop. zshrcWithoutLine undoes it.
func zshrcWithLine(text, add string) (out string, n int, stop string) {
	off := 0
	for l := range strings.Lines(text) {
		n++
		if zshStops(l) {
			return text[:off] + add + "\n" + text[off:], n, strings.TrimSpace(l)
		}
		off += len(l)
	}
	if text == "" {
		return add, 0, ""
	}
	return text + "\n" + add, 0, ""
}

// zshStops tells whether zsh reads no more of .zshrc after l: a top-level
// (unindented) return, exit, or exec with a command (exec with only
// redirections continues). A guarded "… && exec tmux" does not count.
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

// zshrcWithoutLine removes vmchamp's line and the blank line added with
// it; found reports whether there was one.
func zshrcWithoutLine(text string) (out string, found bool) {
	off := 0
	for l := range strings.Lines(text) {
		if isZshrcLine(l) {
			before, after := text[:off], text[off+len(l):]
			if after == "" {
				before = strings.TrimSuffix(before, "\n")
			} else {
				after = strings.TrimPrefix(after, "\n")
			}
			return before + after, true
		}
		off += len(l)
	}
	return text, false
}

// compUninstall removes what --install made for shell.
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
			ui.Problem(w, ui.KindNote, fmt.Sprintf("%s is a link to %s, vmchamp does not write through it; remove the vmchamp line there yourself (the one ending in %q)", tildeHome(it.path, home), tildeHome(it.manual, home), zshrcMark), "")
			continue
		}
		if err := it.remove(); err != nil {
			return err
		}
		what := tildeHome(it.path, home)
		if it.block {
			what = "the vmchamp line from " + what
		}
		fmt.Fprintf(w, "removed %s%s\n", what, ui.Aside("the "+shell+" completion"))
	}
	return nil
}
