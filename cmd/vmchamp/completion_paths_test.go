package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// pathDrive types each line of $CASES and a tab into the interactive
// shell $SH (its words one per line) in a zsh pty, then ^O, which $RC
// binds to append the edited line to $OUT, and ^U to clear the line.
const pathDrive = `zmodload zsh/zpty || exit 3
zpty s ${(f)SH}
zpty -w s "source $RC"
local -a cases=(${(f)CASES}) got
local l n=0 junk
for l in $cases; do
  zpty -n -w s "$l"$'\t'
  sleep 0.3
  zpty -n -w s $'\x0f'
  (( n++ ))
  for i in {1..200}; do
    while zpty -rt s junk; do :; done
    [[ -e $OUT ]] && got=(${(f)"$(<$OUT)"}) && (( $#got >= n )) && break
    sleep 0.05
  done
  zpty -n -w s $'\x15'
done
zpty -d s
`

// Paths are left to the shell (pathCands): ~ stays as typed, a directory
// gets / and no space, a name with a space is quoted by the shell, also
// after = (a bash word break). In real interactive shells, with the real
// vmchamp (this test binary) answering internal complete.
func TestPathCompletionReal(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh (its zpty drives the shells)")
	}
	isolatedProject(t)
	base := t.TempDir()
	home := filepath.Join(base, "home")
	for _, d := range []string{".ssh", "dir with space", "a=bdir"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	for _, f := range []string{".ssh/id_ed25519.pub", ".ssh/known_hosts", "dir with space/file"} {
		os.WriteFile(filepath.Join(home, f), nil, 0o644)
	}
	old := compExe
	t.Cleanup(func() { compExe = old })
	compExe = filepath.Join(base, "vmchamp")
	os.WriteFile(compExe, []byte("#!/bin/sh\nVMCHAMP_TEST_MAIN=1 exec "+shq.Quote(os.Args[0])+` "$@"`+"\n"), 0o755)

	const s = "vmchamp secret add -m app tok "
	cases := []struct{ line, want string }{
		{s + "~/.ss", s + "~/.ssh/"},
		{s + "~/.ssh/id", s + "~/.ssh/id_ed25519.pub "},
		{s + "~/di", s + `~/dir\ with\ space/`},
		{s + `~/dir\ with\ space/f`, s + `~/dir\ with\ space/file `},
		{s + "'dir with space/f", s + "'dir with space/file' "},
		{s + "~/a=", s + "~/a=bdir/"},
		{"vmchamp setup -m ~/di", `vmchamp setup -m ~/dir\ with\ space/`},
		{"vmchamp move -m app ~/di", `vmchamp move -m app ~/dir\ with\ space/`},
		// -m's directory: by vmchamp for the dynamic commands and the
		// static ones (start), also after --machine=.
		{"vmchamp start -m ~/di", `vmchamp start -m ~/dir\ with\ space/`},
		{"vmchamp rm -m ~/.ss", "vmchamp rm -m ~/.ssh/"},
		{"vmchamp filter add -m ~/a=", "vmchamp filter add -m ~/a=bdir/"},
		{"vmchamp secret -m ./di", `vmchamp secret -m ./dir\ with\ space/`},
	}
	var lines []string
	for _, c := range cases {
		lines = append(lines, c.line)
	}
	shells := []struct {
		name, script, rc string
		sh               []string
	}{
		{"bash", "bash", `bind -x '"\C-o": printf "%s|\n" "$READLINE_LINE" >>"$OUT"'`,
			[]string{"bash", "--norc", "--noprofile", "-i"}},
		{"zsh", "zsh", `autoload -U compinit && compinit -u -D
_dump() { print -r -- "$BUFFER|" >>$OUT }
zle -N _dump && bindkey '^O' _dump && bindkey '^U' kill-whole-line`,
			[]string{zsh, "-f", "-i"}},
		{"fish", "fish", `function _dump; printf '%s|\n' (commandline) >>$OUT; end
bind \co _dump`,
			[]string{"fish", "--no-config", "-i"}},
	}
	for _, sh := range shells {
		t.Run(sh.name, func(t *testing.T) {
			if _, err := exec.LookPath(sh.sh[0]); err != nil {
				t.Skip("no " + sh.name)
			}
			var b strings.Builder
			if err := compShells[sh.script](&b, compCommands()); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			script, rc, out := filepath.Join(dir, "vmchamp."+sh.name), filepath.Join(dir, "rc"), filepath.Join(dir, "out")
			os.WriteFile(script, []byte(b.String()), 0o644)
			os.WriteFile(rc, []byte(sh.rc+"\nsource "+shq.Quote(script)+"\ncd "+shq.Quote(home)+"\n"), 0o644)
			cmd := exec.Command(zsh, "-f", "-c", pathDrive)
			cmd.Env = append(os.Environ(), "HOME="+home, "ZDOTDIR="+dir, "HISTFILE=/dev/null",
				"XDG_CONFIG_HOME="+filepath.Join(dir, "config"), "XDG_DATA_HOME="+filepath.Join(dir, "data"),
				"TERM=xterm", "SH="+strings.Join(sh.sh, "\n"), "RC="+rc, "OUT="+out, "CASES="+strings.Join(lines, "\n"))
			if o, err := cmd.CombinedOutput(); err != nil {
				if cmd.ProcessState.ExitCode() == 3 {
					t.Skip("zsh without zpty")
				}
				t.Fatalf("%v\n%s", err, o)
			}
			got, _ := os.ReadFile(out)
			gots := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
			for i, c := range cases {
				g := "(nothing)"
				if i < len(gots) {
					g = strings.TrimSuffix(gots[i], "|")
				}
				if g != c.want {
					t.Errorf("%q: got %q, want %q", c.line, g, c.want)
				}
			}
		})
	}
}
