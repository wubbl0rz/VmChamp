package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// compHome points HOME at a fresh dir, unsets the XDG dirs and ZDOTDIR,
// and fakes zsh's probe with info.
func compHome(t *testing.T, info zshInfo) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, e := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "ZDOTDIR", "BASH_COMPLETION_USER_DIR"} {
		t.Setenv(e, "")
	}
	old, oldFiles := zshProbe, bashCompletionFiles
	zshProbe = func(context.Context) zshInfo { return info }
	bashCompletionFiles = []string{home} // there: no warning
	t.Cleanup(func() { zshProbe, bashCompletionFiles = old, oldFiles })
	return home
}

func compRun(t *testing.T, install bool, home, shell string) (string, error) {
	t.Helper()
	var out strings.Builder
	var err error
	if install {
		err = compInstall(context.Background(), &out, home, shell)
	} else {
		err = compUninstall(context.Background(), &out, home, shell)
	}
	var plain strings.Builder
	for l := range strings.Lines(out.String()) {
		plain.WriteString(ui.Plain(strings.TrimSuffix(l, "\n")) + "\n")
	}
	return plain.String(), err
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// bash and fish: install is idempotent, uninstall removes the loader.
func TestCompInstallBashFish(t *testing.T) {
	for _, tc := range []struct{ shell, rel string }{
		{"bash", ".local/share/bash-completion/completions/vmchamp"},
		{"fish", ".config/fish/completions/vmchamp.fish"},
	} {
		home := compHome(t, zshInfo{})
		path := filepath.Join(home, tc.rel)
		out, err := compRun(t, true, home, tc.shell)
		if err != nil || out != "installed the "+tc.shell+" completion in ~/"+tc.rel+" · a new "+tc.shell+" loads it\n" {
			t.Fatalf("%s install: %v %q", tc.shell, err, out)
		}
		if got := readFile(t, path); got != compLoaders[tc.shell] || !strings.Contains(got, "vmchamp completion "+tc.shell) || !strings.HasPrefix(got, compMarker+"\n") {
			t.Errorf("%s loader:\n%s", tc.shell, got)
		}
		fi, _ := os.Stat(path)
		out, err = compRun(t, true, home, tc.shell)
		if err != nil || out != "already installed: ~/"+tc.rel+"\n" {
			t.Errorf("%s again: %v %q", tc.shell, err, out)
		}
		if fi2, _ := os.Stat(path); !fi2.ModTime().Equal(fi.ModTime()) {
			t.Errorf("%s again wrote the file", tc.shell)
		}
		// An older loader is updated.
		os.WriteFile(path, []byte(compMarker+"\nold\n"), 0o644)
		if out, _ := compRun(t, true, home, tc.shell); !strings.HasPrefix(out, "updated the "+tc.shell+" completion in ~/"+tc.rel) || readFile(t, path) != compLoaders[tc.shell] {
			t.Errorf("%s update: %q", tc.shell, out)
		}
		out, err = compRun(t, false, home, tc.shell)
		if err != nil || out != "removed ~/"+tc.rel+" · the "+tc.shell+" completion\n" || exists(path) {
			t.Errorf("%s uninstall: %v %q", tc.shell, err, out)
		}
		out, err = compRun(t, false, home, tc.shell)
		if err != nil || out != "not installed: the "+tc.shell+" completion\n" {
			t.Errorf("%s uninstall again: %v %q", tc.shell, err, out)
		}
	}
}

// The XDG dirs and BASH_COMPLETION_USER_DIR are honoured.
func TestCompInstallXDG(t *testing.T) {
	home := compHome(t, zshInfo{})
	data, conf, user := filepath.Join(home, "d"), filepath.Join(home, "c"), filepath.Join(home, "u")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CONFIG_HOME", conf)
	compRun(t, true, home, "bash")
	compRun(t, true, home, "fish")
	if !exists(filepath.Join(data, "bash-completion/completions/vmchamp")) || !exists(filepath.Join(conf, "fish/completions/vmchamp.fish")) {
		t.Error("not in the XDG dirs")
	}
	t.Setenv("BASH_COMPLETION_USER_DIR", user+":/elsewhere")
	compRun(t, true, home, "bash")
	if !exists(filepath.Join(user, "completions/vmchamp")) {
		t.Error("not in BASH_COMPLETION_USER_DIR")
	}
}

// Without bash-completion it warns, with the line for ~/.bashrc.
func TestCompInstallNoBashCompletion(t *testing.T) {
	home := compHome(t, zshInfo{})
	bashCompletionFiles = []string{filepath.Join(home, "none")}
	out, err := compRun(t, true, home, "bash")
	if err != nil || !strings.Contains(out, "warning: bash-completion is not installed, and only it loads that file: install it, or put this in ~/.bashrc instead\n  source <(vmchamp completion bash)\n") {
		t.Errorf("%v %q", err, out)
	}
	if exists(filepath.Join(home, ".bashrc")) {
		t.Error("wrote ~/.bashrc")
	}
}

// A file that is not vmchamp's is never replaced or removed.
func TestCompInstallForeign(t *testing.T) {
	zfunc := ""
	home := compHome(t, zshInfo{})
	zfunc = filepath.Join(home, ".zfunc")
	os.MkdirAll(zfunc, 0o755)
	zshProbe = func(context.Context) zshInfo {
		return zshInfo{found: true, ok: true, compdef: true, fpath: []string{zfunc}}
	}
	for shell, path := range map[string]string{
		"bash": filepath.Join(home, ".local/share/bash-completion/completions/vmchamp"),
		"fish": filepath.Join(home, ".config/fish/completions/vmchamp.fish"),
		"zsh":  filepath.Join(zfunc, "_vmchamp"),
	} {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("mine\n"), 0o644)
		_, err := compRun(t, true, home, shell)
		if err == nil || !strings.Contains(err.Error(), path+" is there and not vmchamp's: not replacing it") {
			t.Errorf("%s: %v", shell, err)
		}
		if out, err := compRun(t, false, home, shell); err != nil || out != "not installed: the "+shell+" completion\n" {
			t.Errorf("%s uninstall: %v %q", shell, err, out)
		}
		if readFile(t, path) != "mine\n" {
			t.Errorf("%s: the file changed", shell)
		}
	}
	if exists(filepath.Join(home, ".zshrc")) {
		t.Error("zsh fell back to .zshrc")
	}
}

// zsh: _vmchamp goes into a user-owned fpath dir (not plugins, caches or
// checkouts); .zshrc is untouched.
func TestCompInstallZshFpath(t *testing.T) {
	home := compHome(t, zshInfo{})
	mk := func(rel string) string {
		d := filepath.Join(home, rel)
		os.MkdirAll(d, 0o755)
		return d
	}
	omz := mk(".oh-my-zsh/plugins/git")
	mk(".oh-my-zsh/.git")
	plug := mk(".zsh/plugins/foo")
	cache := mk(".cache/zsh/completions")
	checkout := mk("src/dots/zsh")
	mk("src/dots/.git")
	zfunc := mk(".zfunc")
	rc := filepath.Join(home, ".zshrc")
	os.WriteFile(rc, []byte("fpath=(~/.zfunc $fpath)\nautoload -Uz compinit && compinit\n"), 0o644)
	fpath := []string{"/usr/share/zsh/functions/Completion", omz, plug, cache, checkout, filepath.Join(home, "missing"), zfunc, filepath.Join(home, "later")}
	zshProbe = func(context.Context) zshInfo { return zshInfo{found: true, ok: true, compdef: true, fpath: fpath} }
	out, err := compRun(t, true, home, "zsh")
	if err != nil || out != "installed the zsh completion in ~/.zfunc/_vmchamp · a dir of zsh's fpath; a new zsh loads it\n" {
		t.Fatalf("%v %q", err, out)
	}
	if got := readFile(t, filepath.Join(zfunc, "_vmchamp")); got != compLoaders["zsh"] || !strings.HasPrefix(got, "#compdef vmchamp\n") {
		t.Errorf("loader:\n%s", got)
	}
	if out, _ := compRun(t, true, home, "zsh"); out != "already installed: ~/.zfunc/_vmchamp\n" {
		t.Errorf("again: %q", out)
	}
	if readFile(t, rc) != "fpath=(~/.zfunc $fpath)\nautoload -Uz compinit && compinit\n" {
		t.Error(".zshrc changed")
	}
	// Uninstall finds it even when zsh no longer reports the dir.
	zshProbe = func(context.Context) zshInfo { return zshInfo{} }
	if out, err := compRun(t, false, home, "zsh"); err != nil || out != "removed ~/.zfunc/_vmchamp · the zsh completion\n" || exists(filepath.Join(zfunc, "_vmchamp")) {
		t.Errorf("uninstall: %v %q", err, out)
	}

	zdot := t.TempDir()
	t.Setenv("ZDOTDIR", zdot)
	comp := filepath.Join(zdot, "fn")
	os.MkdirAll(comp, 0o755)
	if d := zshInstallDir(home, []string{"/usr/share/zsh", comp}); d != comp {
		t.Errorf("ZDOTDIR's: %q", d)
	}
	if d := zshInstallDir(home, []string{omz, plug, cache, checkout, home}); d != "" {
		t.Errorf("none: %q", d)
	}
}

// Output that .zshrc prints before the probe's mark is ignored.
func TestParseZshProbe(t *testing.T) {
	info := parseZshProbe("welcome!\n\x1b[1mhi\nvmchamp-zsh-probe 1\n/home/u/.zfunc\n/usr/share/zsh/5.9/functions\nbye\n")
	if !info.ok || !info.compdef || strings.Join(info.fpath, ":") != "/home/u/.zfunc:/usr/share/zsh/5.9/functions" {
		t.Errorf("%+v", info)
	}
	if info := parseZshProbe("vmchamp-zsh-probe 0\n"); !info.ok || info.compdef {
		t.Errorf("%+v", info)
	}
	if info := parseZshProbe("/home/u/.zfunc\n"); info.ok || info.fpath != nil {
		t.Errorf("no mark: %+v", info)
	}
}

// Without a usable fpath dir or compinit the block goes into .zshrc,
// before any line that stops zsh reading; uninstall restores the file
// byte for byte.
func TestCompInstallZshrc(t *testing.T) {
	type tc struct {
		name, rc string
		info     zshInfo
		want     string // the result line
		before   string // the line the block goes before, "" at the end
	}
	end := "added the zsh completion to the end of ~/.zshrc · "
	nofp := zshInfo{found: true, ok: true, compdef: true, fpath: []string{"/usr/share/zsh/functions"}}
	cases := []tc{
		{"plain", "autoload -Uz compinit\ncompinit\n", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"no newline at end", "export X=1", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"no compinit", "PS1='%% '\n", zshInfo{found: true, ok: true}, end + "nothing in your zsh config runs compinit; a new zsh loads it\n", ""},
		{"starship last", "source ~/.zsh/plugins.zsh\neval \"$(starship init zsh)\"\n", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"syntax highlighting last", "source /usr/share/zsh-autosuggestions/zsh-autosuggestions.zsh\nsource /usr/share/zsh-syntax-highlighting/zsh-syntax-highlighting.zsh\n", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"exec tmux", "compinit\nexec tmux\necho never\n", nofp, "added the zsh completion to ~/.zshrc, before line 2 (exec tmux), after which zsh reads no more · no dir of zsh's fpath is yours; a new zsh loads it\n", "exec tmux\n"},
		{"return first", "return\n", nofp, "added the zsh completion to ~/.zshrc, before line 1 (return), after which zsh reads no more · no dir of zsh's fpath is yours; a new zsh loads it\n", "return\n"},
		{"conditional exec", "[[ -z $TMUX ]] && exec tmux\nalias l=ls\n", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"exec redirect", "exec 2>>~/zsh.log\n", nofp, end + "no dir of zsh's fpath is yours; a new zsh loads it\n", ""},
		{"no zsh", "x\n", zshInfo{}, end + "no zsh in PATH to ask for its fpath; a new zsh loads it\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := compHome(t, c.info)
			rc := filepath.Join(home, ".zshrc")
			os.WriteFile(rc, []byte(c.rc), 0o640)
			out, err := compRun(t, true, home, "zsh")
			if err != nil || out != c.want {
				t.Fatalf("%v\n%q\nwant\n%q", err, out, c.want)
			}
			got := readFile(t, rc)
			zshBlock := zshrcLine(home)
			if strings.Count(zshBlock, "\n") != 1 || readFile(t, zshSourcePath(home)) != zshSource {
				t.Errorf("not one line, or no file it sources: %q", zshBlock)
			}
			if c.before == "" {
				if !strings.HasSuffix(got, "\n"+zshBlock) {
					t.Errorf("not at the end:\n%s", got)
				}
			} else if !strings.Contains(got, zshBlock+"\n"+c.before) {
				t.Errorf("not before %q:\n%s", c.before, got)
			}
			if !strings.HasPrefix(got, strings.Split(c.rc, c.before)[0]) || c.before != "" && !strings.HasSuffix(got, c.before+strings.SplitN(c.rc, c.before, 2)[1]) {
				t.Errorf("the rest changed:\n%s", got)
			}
			if fi, _ := os.Stat(rc); fi.Mode().Perm() != 0o640 {
				t.Errorf("mode %v", fi.Mode())
			}
			if out, _ := compRun(t, true, home, "zsh"); out != "already installed: ~/.zshrc\n" || readFile(t, rc) != got {
				t.Errorf("again: %q", out)
			}
			out, err = compRun(t, false, home, "zsh")
			if err != nil || out != "removed the vmchamp line from ~/.zshrc · the zsh completion\nremoved ~/.local/share/vmchamp/completion.zsh · the zsh completion\n" {
				t.Errorf("uninstall: %v %q", err, out)
			}
			if exists(zshSourcePath(home)) {
				t.Error("the sourced file is still there")
			}
			if b := readFile(t, rc); b != c.rc {
				t.Errorf("after uninstall:\n%q\nwant\n%q", b, c.rc)
			}
		})
	}
}

// Without a .zshrc, install creates one and uninstall removes it.
func TestCompInstallZshrcMissing(t *testing.T) {
	home := compHome(t, zshInfo{found: true, ok: true})
	rc := filepath.Join(home, ".zshrc")
	out, err := compRun(t, true, home, "zsh")
	if err != nil || out != "created ~/.zshrc with the zsh completion · nothing in your zsh config runs compinit; a new zsh loads it\n" || readFile(t, rc) != zshrcLine(home) {
		t.Fatalf("%v %q", err, out)
	}
	if _, err := compRun(t, false, home, "zsh"); err != nil || exists(rc) {
		t.Errorf("uninstall: %v, still there: %v", err, exists(rc))
	}
	zdot := t.TempDir()
	t.Setenv("ZDOTDIR", zdot)
	compRun(t, true, home, "zsh")
	if !exists(filepath.Join(zdot, ".zshrc")) || exists(rc) {
		t.Error("not ZDOTDIR's .zshrc")
	}
}

// A symlinked or read-only .zshrc is not written; the lines are printed.
func TestCompInstallZshrcByHand(t *testing.T) {
	home := compHome(t, zshInfo{found: true, ok: true, compdef: true})
	rc := filepath.Join(home, ".zshrc")
	dots := filepath.Join(home, "dots", "zshrc")
	os.MkdirAll(filepath.Dir(dots), 0o755)
	os.WriteFile(dots, []byte("compinit\n"), 0o644)
	os.Symlink(dots, rc)
	out, err := compRun(t, true, home, "zsh")
	zshBlock := zshrcLine(home)
	want := "note: ~/.zshrc is a link to ~/dots/zshrc, vmchamp does not write through it; add this line at its end yourself:\n    " + zshBlock
	if err != nil || out != want || readFile(t, zshSourcePath(home)) != zshSource {
		t.Errorf("link: %v\n%s", err, out)
	}
	if readFile(t, dots) != "compinit\n" {
		t.Error("wrote through the link")
	}
	// Added by hand: uninstall says to remove it by hand.
	os.WriteFile(dots, []byte("compinit\n\n"+zshBlock), 0o644)
	out, err = compRun(t, false, home, "zsh")
	if err != nil || !strings.HasPrefix(out, "note: ~/.zshrc is a link to ~/dots/zshrc, vmchamp does not write through it; remove the vmchamp line there yourself") {
		t.Errorf("link uninstall: %v %q", err, out)
	}
	if readFile(t, dots) != "compinit\n\n"+zshBlock {
		t.Error("uninstall wrote through the link")
	}

	if os.Geteuid() == 0 {
		return
	}
	os.Remove(rc)
	os.WriteFile(rc, []byte("compinit\n"), 0o444)
	out, err = compRun(t, true, home, "zsh")
	if err != nil || !strings.HasPrefix(out, "note: ~/.zshrc is not writable; add this line at its end yourself:\n") {
		t.Errorf("read-only: %v %q", err, out)
	}
	if readFile(t, rc) != "compinit\n" {
		t.Error("wrote the read-only .zshrc")
	}
}

func TestZshStops(t *testing.T) {
	for l, want := range map[string]bool{
		"exec tmux\n":                      true,
		"exec fish":                        true,
		"exec -l zsh\n":                    true,
		"exec \"$SHELL\"\n":                true,
		"return\n":                         true,
		"exit 0\n":                         true,
		"exec\n":                           false,
		"exec 2>>log\n":                    false,
		"exec >/dev/null\n":                false,
		"exec {fd}>f\n":                    false,
		"  exec tmux\n":                    false,
		"\treturn\n":                       false,
		"[[ -z $TMUX ]] && exec tmux\n":    false,
		"# exec tmux\n":                    false,
		"executable=1\n":                   false,
		"eval \"$(starship init zsh)\"\n":  false,
		"source zsh-syntax-highlighting\n": false,
	} {
		if zshStops(l) != want {
			t.Errorf("%q: %v", l, !want)
		}
	}
}

// The .zshrc line sources one file and nothing else; a path with a quote
// stays one word; only the marked line counts as vmchamp's.
func TestZshrcLine(t *testing.T) {
	home := "/home/o'neil"
	t.Setenv("XDG_DATA_HOME", "")
	l := zshrcLine(home)
	want := `[[ -r '/home/o'\''neil/.local/share/vmchamp/completion.zsh' ]] && source '/home/o'\''neil/.local/share/vmchamp/completion.zsh'  ` + zshrcMark + "\n"
	if l != want || !isZshrcLine(l) {
		t.Errorf("%q", l)
	}
	for _, x := range []string{"source ~/x.zsh\n", "# vmchamp completion --install is nice\n", compMarker + "\n"} {
		if isZshrcLine(x) {
			t.Errorf("%q counted as vmchamp's", x)
		}
	}
	text, _, _ := zshrcWithLine("a\nexec tmux\n", l)
	if out, found := zshrcWithoutLine(text); !found || out != "a\nexec tmux\n" {
		t.Errorf("%v %q", found, out)
	}
}

// $SHELL picks the shell; anything else is an error naming the three.
func TestDetectShell(t *testing.T) {
	for sh, want := range map[string]string{"/bin/bash": "bash", "/usr/bin/zsh": "zsh", "/usr/local/bin/fish": "fish"} {
		t.Setenv("SHELL", sh)
		if got, err := detectShell(); err != nil || got != want {
			t.Errorf("%s: %q %v", sh, got, err)
		}
	}
	t.Setenv("SHELL", "/bin/dash")
	if _, err := detectShell(); err == nil || err.Error() != "which shell? $SHELL is /bin/dash, not one of bash, fish, zsh: name the shell" {
		t.Errorf("dash: %v", err)
	}
	t.Setenv("SHELL", "")
	if _, err := detectShell(); err == nil || err.Error() != "which shell? $SHELL is not set: name one of bash, fish, zsh" {
		t.Errorf("none: %v", err)
	}
}

func TestCompletionInstallArgs(t *testing.T) {
	home := t.TempDir()
	env := func(args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"completion"}, args...)...)
		cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "HOME="+home, "XDG_DATA_HOME=", "XDG_CONFIG_HOME=", "SHELL=/bin/fish", "NO_COLOR=1")
		var o, e strings.Builder
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		code := 0
		if x, ok := err.(*exec.ExitError); ok {
			code = x.ExitCode()
		}
		return o.String(), e.String(), code
	}
	if o, e, code := env("--install"); code != 0 || !strings.HasPrefix(o, "installed the fish completion in ~/.config/fish/completions/vmchamp.fish") {
		t.Errorf("$SHELL: %d %q %q", code, o, e)
	}
	if o, _, code := env("fish", "--uninstall"); code != 0 || !strings.HasPrefix(o, "removed ~/.config/fish/completions/vmchamp.fish") {
		t.Errorf("after the shell: %d %q", code, o)
	}
	if _, e, code := env("--install", "--uninstall"); code != 2 || !strings.Contains(e, "error: --install or --uninstall, not both") {
		t.Errorf("both: %d %q", code, e)
	}
	if _, e, code := env("--install", "tcsh"); code != 2 || !strings.Contains(e, `error: unknown shell "tcsh", one of bash, fish, zsh`) {
		t.Errorf("tcsh: %d %q", code, e)
	}
}

// self uninstall removes what --install made; the rest of .zshrc stays.
func TestSelfUninstallCompletions(t *testing.T) {
	home := compHome(t, zshInfo{found: true, ok: true, compdef: true})
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	rc := filepath.Join(home, ".zshrc")
	os.WriteFile(rc, []byte("compinit\nalias l=ls\n"), 0o644)
	for _, sh := range compShellOrder {
		if _, err := compRun(t, true, home, sh); err != nil {
			t.Fatal(err)
		}
	}
	pl := &uninstallPlan{home: home, comps: allCompletions(context.Background(), home)}
	var plain []string
	for _, l := range pl.lines() {
		plain = append(plain, ui.Plain(l))
	}
	got := strings.Join(plain, "\n")
	for _, want := range []string{
		"    the bash completion: ~/.local/share/bash-completion/completions/vmchamp",
		"    the fish completion: ~/.config/fish/completions/vmchamp.fish",
		"    the zsh completion: the vmchamp line in ~/.zshrc",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	var out strings.Builder
	if err := runUninstall(context.Background(), pl, false, true, false, bufio.NewReader(strings.NewReader("")), &out); err != nil {
		t.Fatal(err)
	}
	if exists(bashLoaderPath(home)) || exists(fishLoaderPath(home)) || readFile(t, rc) != "compinit\nalias l=ls\n" {
		t.Errorf("left: %s", readFile(t, rc))
	}
	if items := allCompletions(context.Background(), home); len(items) != 0 {
		t.Errorf("still found: %v", items)
	}
}

// compShim is a PATH dir whose vmchamp runs this test binary's main.
func compShim(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nVMCHAMP_TEST_MAIN=1 exec '" + os.Args[0] + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "vmchamp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// A real bash with bash-completion loads the loader on demand.
func TestCompInstallRealBash(t *testing.T) {
	bc := "/usr/share/bash-completion/bash_completion"
	if _, err := exec.LookPath("bash"); err != nil || !exists(bc) {
		t.Skip("no bash with bash-completion")
	}
	home := compHome(t, zshInfo{})
	if _, err := compRun(t, true, home, "bash"); err != nil {
		t.Fatal(err)
	}
	script := `source ` + bc + `
complete -p vmchamp >/dev/null 2>&1 && echo "loaded before"
if declare -F _comp_load >/dev/null; then _comp_load vmchamp; else __load_completion vmchamp; fi
complete -p vmchamp
COMP_WORDS=(vmchamp scr); COMP_CWORD=1; COMP_LINE="vmchamp scr"; COMP_POINT=${#COMP_LINE}
_vmchamp vmchamp scr vmchamp
printf 'reply %s\n' "${COMPREPLY[@]}"
`
	cmd := exec.Command("bash", "--norc", "--noprofile", "-i", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+compShim(t)+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	o := string(out)
	if err != nil || strings.Contains(o, "loaded before") || !strings.Contains(o, "complete -F _vmchamp vmchamp") || !strings.Contains(o, "reply scratch") {
		t.Errorf("%v\n%s", err, o)
	}
}

// A real fish loads the installed loader and completes.
func TestCompInstallRealFish(t *testing.T) {
	if _, err := exec.LookPath("fish"); err != nil {
		t.Skip("no fish")
	}
	home := compHome(t, zshInfo{})
	if _, err := compRun(t, true, home, "fish"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("fish", "-c", "complete -C 'vmchamp scr'") // with config: --no-config skips the user's completions dir too
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "PATH="+compShim(t)+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "scratch") {
		t.Errorf("%v\n%s", err, out)
	}
}

// A real zsh (via expect) completes from an fpath dir, and from the
// .zshrc block after a starship-like eval and before an exec line.
func TestCompInstallRealZsh(t *testing.T) {
	for _, p := range []string{"zsh", "expect"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("no " + p)
		}
	}
	shim := compShim(t)
	// A fake starship that installs a prompt hook.
	os.WriteFile(filepath.Join(shim, "starship"), []byte("#!/bin/sh\necho 'precmd() { PS1=\"PROMPT> \" }'\n"), 0o755)
	for _, tc := range []struct{ name, rc, want string }{
		{"fpath", "fpath=(~/.zfunc $fpath)\nautoload -Uz compinit && compinit -u\nPS1='PROMPT> '\n", "~/.zfunc/_vmchamp"},
		{"starship", "autoload -Uz compinit && compinit -u\neval \"$(starship init zsh)\"\n", "the end of ~/.zshrc"},
		{"no compinit", "PS1='PROMPT> '\n", "the end of ~/.zshrc"},
		{"return", "PS1='PROMPT> '\nreturn\necho never\n", "before line 2 (return)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			for _, e := range []string{"ZDOTDIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
				t.Setenv(e, "")
				os.Unsetenv(e) // unset, not empty: zsh reads $ZDOTDIR/.zshrc if it is set at all
			}
			t.Setenv("PATH", shim+":"+os.Getenv("PATH"))
			if tc.name == "fpath" {
				os.MkdirAll(filepath.Join(home, ".zfunc"), 0o755)
			}
			os.WriteFile(filepath.Join(home, ".zshrc"), []byte(tc.rc), 0o644)
			out, err := compRun(t, true, home, "zsh")
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("%v %q", err, out)
			}
			exp := `set timeout 10
spawn zsh -i
expect "PROMPT> "
send "vmchamp scr\t"
expect {
  "vmchamp scratch" { puts "\nCOMPLETED"; exit 0 }
  timeout { puts "\nTIMEOUT"; exit 1 }
}
`
			cmd := exec.Command("expect", "-c", exp)
			cmd.Env = append(os.Environ(), "TERM=dumb")
			b, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(b), "COMPLETED") {
				t.Errorf("%v\n%s", err, b)
			}
			if _, err := compRun(t, false, home, "zsh"); err != nil || readFile(t, filepath.Join(home, ".zshrc")) != tc.rc {
				t.Errorf("uninstall: %v", err)
			}
		})
	}
}
