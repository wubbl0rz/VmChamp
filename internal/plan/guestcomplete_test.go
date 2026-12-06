package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// guestUsages are the usage lines of the machine's commands, from their
// scripts' usage texts (vmchamp-info's, vmchamp-open's three): each
// "usage:" line and the lines after it that start with a command.
func guestUsages(t *testing.T) []string {
	t.Helper()
	var lines []string
	for _, text := range []string{infoScript, openScriptText()} {
		in := false
		for _, l := range strings.Split(text, "\n") {
			f := strings.Fields(l)
			switch {
			case strings.HasPrefix(l, "usage: "):
				in = true
				lines = append(lines, strings.TrimPrefix(l, "usage: "))
			case in && len(f) > 0 && strings.HasPrefix(f[0], "vmchamp-") && strings.HasPrefix(l, " "):
				lines = append(lines, strings.TrimSpace(l))
			default:
				in = false
			}
		}
	}
	if len(lines) < 8 {
		t.Fatalf("too few usage lines: %q", lines)
	}
	return lines
}

// guestComplete runs the bash completion of the machine for line (the
// words typed, the last one completed) and returns its candidates.
func guestComplete(t *testing.T, dir, line string) []string {
	t.Helper()
	script := `for f in "$1"/*; do source "$f"; done
read -ra COMP_WORDS <<<"$2"; [[ $2 == *" " ]] && COMP_WORDS+=("")
COMP_CWORD=$((${#COMP_WORDS[@]} - 1)) COMP_LINE=$2 COMP_POINT=${#2}
spec=$(complete -p "${COMP_WORDS[0]}") || { echo "NO COMPLETION"; exit 0; }
fn=${spec#*-F }; fn=${fn%% *}
PATH=/nonexistent
"$fn" "${COMP_WORDS[0]}" "${COMP_WORDS[COMP_CWORD]}" "${COMP_WORDS[COMP_CWORD-1]}"
printf '%s\n' "${COMPREPLY[@]}"`
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", script, "bash", dir, line).CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v\n%s", line, err, out)
	}
	return strings.Fields(string(out))
}

// Every command of the machine, each subcommand and option its usage
// names, completes in bash (the machine's shell): a new option or
// command without completion fails here. The options are offered where
// the usage line has them, after its subcommands.
func TestGuestCompletionCoversUsage(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"vmchamp-info": infoCompletion, "vmchamp-forward": forwardCompletionText(), "vmchamp-open": openCompletionText()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commands := map[string]bool{}
	word := regexp.MustCompile(`^[a-z]+$`)
	for _, u := range guestUsages(t) {
		f := strings.Fields(u)
		i := slices.IndexFunc(f, func(w string) bool { return strings.HasPrefix(w, "vmchamp-") })
		cmd, rest := f[i], f[i+1:]
		commands[cmd] = true
		var subs []string
		for _, raw := range rest {
			w := strings.Trim(raw, "[]|")
			switch {
			case w == "--" || w == "":
			case strings.HasPrefix(w, "-"):
				line := strings.Join(append(append([]string{cmd}, subs...), "-"), " ")
				if got := guestComplete(t, dir, line); !slices.Contains(got, w) {
					t.Errorf("%s (usage %q): no %s in %q", line, u, w, got)
				}
			case word.MatchString(raw): // a bare word: a subcommand; [path] is none
				line := strings.Join(append(append([]string{cmd}, subs...), ""), " ")
				if got := guestComplete(t, dir, line); !slices.Contains(got, w) {
					t.Errorf("%q (usage %q): no %s in %q", line, u, w, got)
				}
				subs = append(subs, w)
			}
		}
		// --help at each level with a subcommand, and at the top.
		line := strings.Join(append(append([]string{cmd}, subs...), "--"), " ")
		if got := guestComplete(t, dir, line); !slices.Contains(got, "--help") {
			t.Errorf("%s: no --help in %q", line, got)
		}
	}
	// The editors' commands are vmchamp-open by another name.
	for _, e := range bridge.Editors {
		commands[e.Command] = true
		if got := guestComplete(t, dir, e.Command+" --"); !slices.Contains(got, "--help") {
			t.Errorf("%s: no --help in %q", e.Command, got)
		}
	}
	for _, c := range []string{"vmchamp-info", "vmchamp-forward", "vmchamp-copy", "vmchamp-open"} {
		if !commands[c] {
			t.Errorf("no usage line of %s", c)
		}
	}
	// vmchamp-open takes a path after --, vmchamp-copy nothing after
	// --help: bash's own file completion (-o default) and none.
	if got := guestComplete(t, dir, "vmchamp-open -- -"); len(got) != 0 {
		t.Errorf("vmchamp-open after --: %q", got)
	}
	if got := guestComplete(t, dir, "vmchamp-copy --help -"); len(got) != 0 {
		t.Errorf("vmchamp-copy --help -: %q", got)
	}
}
