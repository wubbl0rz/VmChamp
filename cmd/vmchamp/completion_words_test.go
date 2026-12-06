package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A word of a command's that is another command's name (filter rm,
// features rm) does not bring in that command's candidates (rm's
// machine names), in fish, bash and zsh: the command is the first word.
// A fake vmchamp (compExe) gives the names and filter's candidates.
func TestCompletionCommandWord(t *testing.T) {
	fixture := []compCommand{
		{name: "rm", target: true, names: machineNames, multi: true},
		{name: "features", args: []string{"new", "rm"}, subNames: featureNames},
		{name: "filter", dynamic: "internal complete filter"},
	}
	dir, bin := t.TempDir(), t.TempDir()
	old := compExe
	compExe = filepath.Join(bin, "vmchamp")
	t.Cleanup(func() { compExe = old })
	os.WriteFile(compExe, []byte(`#!/bin/sh
case "$*" in
'internal complete machines') echo mach1 ;;
'internal complete features') echo feat1 ;;
'internal complete filter rm ') printf 't9\ttimed\n' ;;
esac
`), 0o755)
	cases := []struct{ line, want, not string }{
		{"vmchamp rm ", "mach1", ""},
		{"vmchamp filter rm ", "t9", "mach1"},
		{"vmchamp filter rm t9 ", "", "mach1"},
		{"vmchamp features rm ", "feat1", "mach1"},
	}
	check := func(shell, line, want, not, got string) {
		t.Helper()
		if want != "" && !strings.Contains(got, want) {
			t.Errorf("%s %q: no %q in:\n%s", shell, line, want, got)
		}
		if not != "" && strings.Contains(got, not) {
			t.Errorf("%s %q: unwanted %q in:\n%s", shell, line, not, got)
		}
	}

	t.Run("fish", func(t *testing.T) {
		fish, err := exec.LookPath("fish")
		if err != nil {
			t.Skip("no fish")
		}
		var b strings.Builder
		if err := fishCompletion(&b, fixture); err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(dir, "vmchamp.fish")
		os.WriteFile(script, []byte(b.String()), 0o644)
		for _, c := range cases {
			cmd := exec.Command(fish, "--no-config", "-c", "cd $argv[1]; source $argv[2]; complete -C $argv[3]", dir, script, c.line)
			cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+dir, "XDG_DATA_HOME="+dir)
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%q: %v\n%s", c.line, err, got)
			}
			check("fish", c.line, c.want, c.not, string(got))
		}
	})

	t.Run("bash", func(t *testing.T) {
		if _, err := exec.LookPath("bash"); err != nil {
			t.Skip("no bash")
		}
		var b strings.Builder
		if err := bashCompletion(&b, fixture); err != nil {
			t.Fatal(err)
		}
		for _, c := range cases {
			// The line as words, the last the one completed ("" after a space).
			cmd := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
read -ra COMP_WORDS <<<"$1"; [[ $1 == *" " ]] && COMP_WORDS+=("")
COMP_CWORD=$((${#COMP_WORDS[@]} - 1)) COMP_LINE=$1 COMP_POINT=${#1}; _vmchamp; printf '%s\n' "${COMPREPLY[@]}"`, "bash", c.line)
			cmd.Dir = dir
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%q: %v\n%s", c.line, err, got)
			}
			check("bash", c.line, c.want, c.not, string(got))
		}
	})

	t.Run("zsh", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skip("no zsh")
		}
		var b strings.Builder
		if err := zshCompletion(&b, fixture); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "_vmchamp"), []byte(b.String()), 0o644)
		os.WriteFile(filepath.Join(dir, "init.zsh"), []byte(zshCompInit), 0o644)
		os.WriteFile(filepath.Join(dir, "drive.zsh"), []byte(zshDrive), 0o644)
		for i, c := range cases {
			hits := filepath.Join(dir, fmt.Sprintf("hits-%d", i))
			cmd := exec.Command(zsh, "-f", filepath.Join(dir, "drive.zsh"))
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "ZSH="+zsh, "MODE=source", "DIR="+dir, "HITS="+hits, "LINE="+c.line)
			if out, err := cmd.CombinedOutput(); err != nil {
				if cmd.ProcessState.ExitCode() == 3 {
					t.Skip("zsh without zpty")
				}
				t.Fatalf("%q: %v\n%s", c.line, err, out)
			}
			if _, err := os.Stat(hits + ".nocompinit"); err == nil {
				t.Skipf("%s: compinit not found in its fpath", zsh)
			}
			if _, err := os.Stat(hits + ".ready"); err != nil {
				t.Fatalf("%q: zsh did not get ready in time", c.line)
			}
			got, _ := os.ReadFile(hits)
			check("zsh", c.line, c.want, c.not, string(got))
		}
	})
}
