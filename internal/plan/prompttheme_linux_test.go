package plan

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The script has both palettes, ui's.
func TestPromptPalettes(t *testing.T) {
	s := promptScript(InfoFile)
	for _, mode := range []string{"all", "internet", "filtered", "closed"} {
		for _, light := range []bool{false, true} {
			if c := `$'\e[` + ui.ModeSGR(mode, light) + `m'`; !strings.Contains(s, c) {
				t.Errorf("%s light=%v: no %s", mode, light, c)
			}
		}
	}
}

// The prompt's palette: the theme the record names (the config's) wins,
// else VMCHAMP_THEME; without either (and no terminal to ask) dark. The
// shell exports what it took.
func TestPromptTheme(t *testing.T) {
	me := whoami(t)
	prompt := func(sgr string) string {
		return "\x01\x1b[" + sgr + "m\x02" + me + "@m\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
	}
	code := `printf '%s|%s' "${PS1@P}" "$VMCHAMP_THEME"`
	for _, c := range []struct {
		name, info string
		env        []string
		sgr, theme string
	}{
		{"env light", "name=m\nnetwork=internet\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;71", "light"},
		{"env dark", "name=m\nnetwork=internet\n", []string{"VMCHAMP_THEME=dark"}, "01;38;5;114", "dark"},
		{"env light, filtered", "name=m\nnetwork=filtered\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;172", "light"},
		{"env light, all", "name=m\nnetwork=all\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;133", "light"},
		{"env light, closed", "name=m\nnetwork=closed\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;245", "light"},
		{"record light over env", "name=m\nnetwork=internet\ntheme=light\n", []string{"VMCHAMP_THEME=dark"}, "01;38;5;71", "light"},
		{"record dark over env", "name=m\nnetwork=internet\ntheme=dark\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;114", "dark"},
		{"record auto, env", "name=m\nnetwork=internet\ntheme=\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;71", "light"},
		{"env garbage", "name=m\nnetwork=internet\n", []string{"VMCHAMP_THEME=$(id)"}, "01;38;5;114", "dark"},
		{"nothing", "name=m\nnetwork=internet\n", nil, "01;38;5;114", "dark"},
	} {
		got := promptBashEnv(t, []byte(c.info), code, false, c.env...)
		if want := prompt(c.sgr) + "|" + c.theme; got != want {
			t.Errorf("%s: got %q, want %q", c.name, got, want)
		}
	}
	// A start that changes the config's theme shows at the next prompt.
	got := promptBashEnv(t, []byte("name=m\nnetwork=internet\n"),
		`a=${PS1@P}; printf 'name=m\nnetwork=internet\ntheme=light\n' > machine; for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done; b=${PS1@P}; `+
			`[[ $a == *'[01;38;5;114m'* && $b == *'[01;38;5;71m'* ]] && echo changed`, false, "VMCHAMP_THEME=dark")
	if got != "changed\n" {
		t.Errorf("theme changed: %q", got)
	}
}

// __vmchamp_bg_light reads the terminal's OSC 11 answer as ui does:
// both terminators, 1 to 4 hex digits; garbage is no answer.
func TestPromptBgLight(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b]11;rgb:ffff/ffff/ffff\a":              "light",
		"\x1b]11;rgb:fdfd/f6f6/e3e3\x1b\\\x1b[?62c": "light",
		"\x1b]11;rgb:8181/8181/8181\a":              "light",
		"\x1b]11;rgb:7e7e/7e7e/7e7e\a":              "dark",
		"\x1b]11;rgb:00/2b/36\a":                    "dark",
		"\x1b]11;rgb:f/f/f\x1b\\":                   "light",
		"\x1b]11;rgb:0000/ffff/0000\a":              "light",
		"\x1b]11;rgb:0000/0000/ffff\a":              "dark",
		"\x1b]11;rgb:ffff/ffff/ffff":                "none",
		"\x1b]11;rgb:fffff/0/0\a":                   "none",
		"\x1b[?62;22c":                              "none",
		"":                                          "none",
	} {
		got := promptBashEnv(t, nil, `__vmchamp_bg_light "$ANSWER"; case $? in 0) echo light ;; 1) echo dark ;; *) echo none ;; esac`, false,
			"VMCHAMP_THEME=dark", "ANSWER="+in)
		if got != want+"\n" {
			t.Errorf("%q: got %q, want %s", in, got, want)
		}
	}
}

// In a terminal without VMCHAMP_THEME the shell asks it (OSC 11, DA1)
// and takes its answer; one that answers only DA1 is dark at once; the
// terminal's mode is back as it was.
func TestPromptAsksTerminal(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	if _, err := exec.LookPath("stty"); err != nil {
		t.Skip("no stty")
	}
	for _, c := range []struct {
		name, answer, want string
	}{
		{"light", "\x1b]11;rgb:ffff/ffff/ffff\x1b\\\x1b[?62;22c", "light"},
		{"dark", "\x1b]11;rgb:1e1e/1e1e/2e2e\a\x1b[?62;22c", "dark"},
		{"only DA1", "\x1b[?1;2c", "dark"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			script := filepath.Join(dir, "prompt.bash")
			if err := os.WriteFile(script, []byte(promptScript(filepath.Join(dir, "machine"))), 0o644); err != nil {
				t.Fatal(err)
			}
			m, s := openPTY(t)
			out := filepath.Join(dir, "out")
			cmd := exec.Command("bash", "--norc", "--noprofile", "-i", "-c",
				`s=$(stty -g); . "$1"; [[ $(stty -g) == "$s" ]] && r=restored; echo "$VMCHAMP_THEME $r" > "$2"`, "bash", script, out)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = s, s, s
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TERM=xterm-256color"}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			s.Close()
			go func() {
				var seen []byte
				buf := make([]byte, 256)
				answered := false
				for {
					n, err := m.Read(buf)
					seen = append(seen, buf[:n]...)
					if !answered && bytes.Contains(seen, []byte("\x1b]11;?\a\x1b[c")) {
						m.Write([]byte(c.answer))
						answered = true
					}
					if err != nil {
						return
					}
				}
			}()
			start := time.Now()
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(out)
			if got := string(b); got != c.want+" restored\n" {
				t.Errorf("got %q, want %q", got, c.want+" restored\n")
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
}

// openPTY is a new pseudo terminal: its master and its slave.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("no pty: %v", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	s, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	return m, s
}
