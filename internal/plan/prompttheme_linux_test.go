package plan

import (
	"bytes"
	"io"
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
	s := promptScript(InfoFile, ThemeFile)
	for _, mode := range []string{"all", "internet", "filtered", "closed"} {
		for _, light := range []bool{false, true} {
			if c := `$'\e[` + ui.ModeSGR(mode, light) + `m'`; !strings.Contains(s, c) {
				t.Errorf("%s light=%v: no %s", mode, light, c)
			}
		}
	}
}

// The prompt's palette: the theme the record names (the config's) wins,
// else VMCHAMP_THEME, else the one vmchamp start remembered
// (ThemeFile), else dark. The shell exports nothing of its own.
func TestPromptTheme(t *testing.T) {
	me := whoami(t)
	prompt := func(sgr string) string {
		return "\x01\x1b[" + sgr + "m\x02" + me + "@m\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
	}
	for _, c := range []struct {
		name, info, remembered string
		env                    []string
		sgr, theme             string
	}{
		{"env light", "name=m\nnetwork=internet\n", "", []string{"VMCHAMP_THEME=light"}, "01;38;5;71", "light"},
		{"env dark", "name=m\nnetwork=internet\n", "", []string{"VMCHAMP_THEME=dark"}, "01;38;5;114", "dark"},
		{"env light, filtered", "name=m\nnetwork=filtered\n", "", []string{"VMCHAMP_THEME=light"}, "01;38;5;172", "light"},
		{"env light, all", "name=m\nnetwork=all\n", "", []string{"VMCHAMP_THEME=light"}, "01;38;5;133", "light"},
		{"env light, closed", "name=m\nnetwork=closed\n", "", []string{"VMCHAMP_THEME=light"}, "01;38;5;245", "light"},
		{"record light over env", "name=m\nnetwork=internet\ntheme=light\n", "dark\n", []string{"VMCHAMP_THEME=dark"}, "01;38;5;71", "dark"},
		{"record dark over env", "name=m\nnetwork=internet\ntheme=dark\n", "light\n", []string{"VMCHAMP_THEME=light"}, "01;38;5;114", "light"},
		{"record auto, env", "name=m\nnetwork=internet\ntheme=\n", "", []string{"VMCHAMP_THEME=light"}, "01;38;5;71", "light"},
		{"env over remembered", "name=m\nnetwork=internet\n", "light\n", []string{"VMCHAMP_THEME=dark"}, "01;38;5;114", "dark"},
		{"record over remembered", "name=m\nnetwork=internet\ntheme=dark\n", "light\n", nil, "01;38;5;114", ""},
		{"remembered light", "name=m\nnetwork=internet\n", "light\n", nil, "01;38;5;71", ""},
		{"remembered light, no newline", "name=m\nnetwork=internet\ntheme=\n", "light", nil, "01;38;5;71", ""},
		{"remembered dark", "name=m\nnetwork=internet\n", "dark\n", nil, "01;38;5;114", ""},
		{"remembered garbage", "name=m\nnetwork=internet\n", "$(id)\n", nil, "01;38;5;114", ""},
		{"env garbage, remembered", "name=m\nnetwork=internet\n", "light\n", []string{"VMCHAMP_THEME=$(id)"}, "01;38;5;71", "$(id)"},
		{"env garbage", "name=m\nnetwork=internet\n", "", []string{"VMCHAMP_THEME=$(id)"}, "01;38;5;114", "$(id)"},
		{"nothing", "name=m\nnetwork=internet\n", "", nil, "01;38;5;114", ""},
	} {
		code := `printf '%s|%s' "${PS1@P}" "${VMCHAMP_THEME-}"`
		if c.remembered != "" {
			code = `printf '%s' ` + shqTest(c.remembered) + ` > theme; __vmchamp_prompt; ` + code
		}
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
	// So does one that remembers another theme, in a plain ssh session.
	got = promptBashEnv(t, []byte("name=m\nnetwork=internet\n"),
		`a=${PS1@P}; echo light > theme; for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done; b=${PS1@P}; `+
			`[[ $a == *'[01;38;5;114m'* && $b == *'[01;38;5;71m'* ]] && echo changed`, false)
	if got != "changed\n" {
		t.Errorf("remembered theme changed: %q", got)
	}
}

// shqTest quotes s for bash, in single quotes.
func shqTest(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// The machine never asks the terminal (OSC 11, DA1): the script has no
// query, and an interactive bash on a terminal, with neither the
// record's theme nor VMCHAMP_THEME, writes nothing to it while it reads
// the script, nor reads from it.
func TestPromptNeverAsksTerminal(t *testing.T) {
	s := promptScript(InfoFile, ThemeFile)
	for _, q := range []string{`]11;`, `\e[c`, `\033[c`, "stty", "read -r -s", "-t 0."} {
		if strings.Contains(s, q) {
			t.Errorf("the prompt script asks the terminal: has %q", q)
		}
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "prompt.bash")
	if err := os.WriteFile(script, []byte(promptScript(filepath.Join(dir, "machine"), filepath.Join(dir, "theme"))), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine"), []byte("name=m\nnetwork=internet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, sl := openPTY(t)
	out := filepath.Join(dir, "out")
	// Typed ahead, as by a quick user: still there after the script.
	if _, err := m.Write([]byte("typed\n")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "--norc", "--noprofile", "-i", "-c",
		`. "$1"; IFS= read -r l; echo "$l|${VMCHAMP_THEME-}" > "$2"`, "bash", script, out)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = sl, sl, sl
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TERM=xterm-256color"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sl.Close()
	seen := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(m)
		seen <- b
	}()
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("bash hangs")
	}
	m.Close()
	if b := <-seen; bytes.Contains(b, []byte("\x1b]11")) || bytes.Contains(b, []byte("\x1b[c")) {
		t.Errorf("asked the terminal: %q", b)
	}
	if b, _ := os.ReadFile(out); string(b) != "typed|\n" {
		t.Errorf("got %q, want the typed line and no VMCHAMP_THEME", b)
	}
}

// RememberTheme writes the theme into the file only when it holds
// another, quietly where it cannot, and nothing for no theme.
func TestRememberTheme(t *testing.T) {
	if RememberTheme("") != "" || RememberTheme("auto") != "" || RememberTheme("$(id)") != "" {
		t.Error("a snippet for no theme")
	}
	s := RememberTheme("light")
	if !strings.Contains(s, ThemeFile) || !strings.HasPrefix(s, "sh -c ") {
		t.Fatalf("snippet %q", s)
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "theme")
	run := func(theme string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", strings.ReplaceAll(RememberTheme(theme), ThemeFile, f)+"echo next").CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	read := func() string { b, _ := os.ReadFile(f); return string(b) }
	// No dir for it (an older machine): quiet, the session goes on.
	f = filepath.Join(dir, "none", "theme")
	if out := run("light"); out != "next\n" {
		t.Errorf("no dir: output %q", out)
	}
	f = filepath.Join(dir, "theme")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run("light")
	if got := read(); got != "light\n" {
		t.Errorf("got %q", got)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	os.Chtimes(f, old, old)
	run("light")
	if fi, _ := os.Stat(f); !fi.ModTime().Equal(old) {
		t.Error("the same theme written again")
	}
	run("dark")
	if got := read(); got != "dark\n" {
		t.Errorf("got %q", got)
	}
	// Not writable: quiet, the session goes on.
	os.Chmod(f, 0o444)
	if os.Geteuid() != 0 {
		if out := run("light"); out != "next\n" || read() != "dark\n" {
			t.Errorf("read-only: output %q, file %q", out, read())
		}
	}
}

// Setup makes ThemeFile (0644) at every start and keeps what start
// remembered in it; something else in its place becomes the file.
func TestSetupThemeFile(t *testing.T) {
	if !strings.Contains(Setup(Machine{User: "u"}), `chown "$u" `+ThemeFile+";") {
		t.Error("ThemeFile not the user's")
	}
	m := newSetupMachine(t)
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA", Hostname: "h"}
	f := filepath.Join(m.dir, "theme")
	m.run(mc)
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o644 || fi.Size() != 0 {
		t.Fatalf("theme file: %v %v", fi, err)
	}
	os.WriteFile(f, []byte("light\n"), 0o644)
	m.run(mc)
	if got := m.read("theme"); got != "light\n" {
		t.Errorf("kept: %q", got)
	}
	os.Remove(f)
	os.Mkdir(f, 0o755)
	m.run(mc)
	if fi, err := os.Stat(f); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("a dir in its place: %v %v", fi, err)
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
