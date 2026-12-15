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
			var got []string
			e.confirm = func(code string) string {
				got = append(got, code)
				switch code {
				case "cloud-fox":
					return "ok"
				case "10m cloud-fox":
					return "ok-10m"
				case "blue-lamp":
					return "ok-later"
				case "no":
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
				{[]string{"no"}, "error: no question is open (2 minutes are over, or it was answered)\n", 1},
				{[]string{"cloud-fox"}, "allowed\n", 0},
				{[]string{"10m", "cloud-fox"}, "allowed for 10 minutes\n", 0},
				{[]string{"blue-lamp"}, "allowed · run the command again within 2 min\n", 0},
				{[]string{"cloud", "fox"}, "error: wrong code: one more try\n", 1},
			} {
				if out, code := run(tc.args...); code != tc.code || out != tc.out {
					t.Errorf("%q: %d %q, want %d %q", tc.args, code, out, tc.code, tc.out)
				}
			}
			if strings.Join(got, "|") != "lazy-cat|no|cloud-fox|10m cloud-fox|blue-lamp|cloud fox" {
				t.Errorf("the host got %q", got)
			}
		})
	}
}
