package plan

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// vmchamp-confirm through the real --serve and bridge: the code reaches
// the host (its words as typed, one space between), the answer comes
// back as a message and an exit code. --serve must pass the request on
// (it once dropped it as an unknown op).
func TestConfirmScript(t *testing.T) {
	guestScript(t)
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			link := filepath.Join(filepath.Dir(e.script), "vmchamp-confirm")
			if err := os.Symlink(e.script, link); err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) (string, int) {
				c := exec.Command(shell[0], append(append(shell[1:len(shell):len(shell)], link), args...)...)
				c.Dir = e.work
				c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
				out, _ := c.CombinedOutput()
				return string(out), c.ProcessState.ExitCode()
			}
			const notCode = "error: a code is two words, as in: vmchamp-confirm cloud-fox\n  vmchamp-confirm --help\n"
			var got []string
			e.confirm = func(code string) string {
				got = append(got, code)
				switch code {
				case "cloud-fox":
					return "ok"
				case "blue-lamp":
					return "ok-later"
				case "lock-me":
					return "locked"
				case "no-one":
					return "none"
				}
				return "wrong"
			}
			e.withBridge(func(string) (bridge.Editor, string, []string, error) {
				return bridge.Editor{}, "", nil, errors.New("no")
			})
			for _, tc := range []struct {
				args []string
				out  string
				code int
			}{
				{[]string{"lazy-cat"}, "error: wrong code: one more try\n", 1},
				{[]string{"no-one"}, "error: no question is open (2 minutes are over, or it was answered)\n", 1},
				{[]string{"cloud-fox"}, "allowed\n", 0},
				{[]string{"blue-lamp"}, "allowed · run the command again within 2 min\n", 0},
				{[]string{"cloud", "fox"}, "error: wrong code: one more try\n", 1},
				{[]string{"lock-me"}, "error: too many wrong codes: locked · the notification on the host says until when\n", 1},
				// Not two words of letters: a usage error, the host is
				// not asked and no try is spent.
				{[]string{"5m", "cloud-fox"}, notCode, 1},
				{[]string{"cloud"}, notCode, 1},
				{[]string{"cloud-fox-x"}, notCode, 1},
				{[]string{"cloud-fox;id"}, notCode, 1},
				{[]string{"*", "fox"}, notCode, 1},
			} {
				if out, code := run(tc.args...); code != tc.code || out != tc.out {
					t.Errorf("%q: %d %q, want %d %q", tc.args, code, out, tc.code, tc.out)
				}
			}
			if strings.Join(got, "|") != "lazy-cat|no-one|cloud-fox|blue-lamp|cloud fox|lock-me" {
				t.Errorf("the host got %q", got)
			}
		})
	}
}
