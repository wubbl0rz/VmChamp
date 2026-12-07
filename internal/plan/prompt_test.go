package plan

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// promptBash runs code in an interactive bash (no rc files) after
// sourcing the prompt script, which reads info (nil: no InfoFile), and
// returns its stdout. root runs it as root of a user namespace.
func promptBash(t *testing.T, info []byte, code string, root bool) string {
	t.Helper()
	return promptBashEnv(t, info, code, root)
}

// promptBashEnv is promptBash with env added to its environment.
func promptBashEnv(t *testing.T, info []byte, code string, root bool, env ...string) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	infoFile := filepath.Join(dir, "machine")
	if info != nil {
		if err := os.WriteFile(infoFile, info, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(dir, "prompt.bash")
	if err := os.WriteFile(script, []byte(promptScript(infoFile, filepath.Join(dir, "theme"))), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"bash", "--norc", "--noprofile", "-i", "-c", `. "$1"; ` + code, "bash", script}
	if root {
		args = append([]string{"unshare", "--user", "--map-root-user"}, args...)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TERM=xterm-256color"}, env...)
	out, err := cmd.Output()
	if err != nil {
		if root {
			t.Skipf("no user namespace: %v", err)
		}
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func whoami(t *testing.T) string {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return u.Username
}

// The prompt of each mode: user@machine in the mode's color, the path
// bold blue, $ plain; with an unknown mode or no InfoFile uncolored.
func TestPromptModes(t *testing.T) {
	me := whoami(t)
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	for _, c := range []struct {
		info        string
		color, name string
	}{
		{"name=myproj\nuser=x\nbackend=vm\nnetwork=internet\nhost_alias=\n", "\x1b[01;38;5;114m", "myproj"},
		{"name=myproj\nbackend=container\nnetwork=filtered\nmount=/work:~/p=x\n", "\x1b[01;38;5;221m", "myproj"},
		{"network=closed\nname=a$(id)`b`\n", "\x1b[01;38;5;245m", "a$(id)`b`"},
		{"name=myproj\nnetwork=all\n", "\x1b[01;38;5;176m", "myproj"},
		{"name=myproj\nnetwork=bogus\n", "", "myproj"},
		{"", "", host},
	} {
		info := []byte(c.info)
		if c.info == "" {
			info = nil
		}
		got := promptBash(t, info, `printf '%s' "${PS1@P}"`, false)
		want := "\x01" + c.color + "\x02" + me + "@" + c.name + "\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
		if got != want {
			t.Errorf("%q: got %q, want %q", c.info, got, want)
		}
	}
}

// root's: root@machine bold red, the path uncolored, #.
func TestPromptRoot(t *testing.T) {
	got := promptBash(t, []byte("name=myproj\nnetwork=filtered\n"), `printf '%s' "${PS1@P}"`, true)
	if want := "\x01\x1b[01;31m\x02root@myproj\x01\x1b[0m\x02:~# "; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A mode changed in place shows at the next prompt: the hook reads
// InfoFile anew.
func TestPromptModeChanges(t *testing.T) {
	got := promptBash(t, []byte("name=m\nnetwork=internet\n"),
		`a=${PS1@P}; printf 'name=m\nnetwork=closed\n' > machine; for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done; b=${PS1@P}; `+
			`[[ $a == *'[01;38;5;114m'* && $b == *'[01;38;5;245m'* ]] && echo changed`, false)
	if got != "changed\n" {
		t.Errorf("got %q", got)
	}
}

// What the distros' rc files set after the system bashrc (their
// /etc/skel/.bashrc, as the images have them) gives way to ours at the
// first prompt; a PS1 of the user's stays, and so does a PROMPT_COMMAND
// the user sets after.
func TestPromptDistroDefaults(t *testing.T) {
	debianSkel := `color_prompt=yes
if [ "$color_prompt" = yes ]; then
    PS1='${debian_chroot:+($debian_chroot)}\[\033[01;32m\]\u@\h\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ '
else
    PS1='${debian_chroot:+($debian_chroot)}\u@\h:\w\$ '
fi
case "$TERM" in
xterm*|rxvt*)
    PS1="\[\e]0;${debian_chroot:+($debian_chroot)}\u@\h: \w\a\]$PS1"
    ;;
esac`
	for name, rc := range map[string]string{
		"debian skel":           debianSkel,
		"debian skel, no color": strings.Replace(debianSkel, "color_prompt=yes", "", 1),
		"debian bash.bashrc":    `PS1='${debian_chroot:+($debian_chroot)}\u@\h:\w\$ '`,
		"arch skel":             `PS1='[\u@\h \W]\$ '`,
		"fedora bashrc":         `[ "$PS1" = "\\s-\\v\\\$ " ] && PS1="[\u@\h \W]\\$ "; PS1="[\u@\h \W]\\$ "`,
		"bash's":                `PS1='\s-\v\$ '`,
		"user's PROMPT_COMMAND": `PROMPT_COMMAND='true'; PS1='[\u@\h \W]\$ '`,
	} {
		got := promptBash(t, []byte("name=m\nnetwork=all\n"), rc+`
for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done
[[ $PS1 == "$__vmchamp_ps1" ]] && echo ours`, false)
		if got != "ours\n" {
			t.Errorf("%s: got %q", name, got)
		}
	}
	got := promptBash(t, []byte("name=m\nnetwork=all\n"), `PS1='\u \w> '
for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done
printf '%s' "$PS1"`, false)
	if got != `\u \w> ` {
		t.Errorf("the user's PS1: got %q", got)
	}
	// Sourced twice (Fedora's ~/.bashrc sources /etc/bashrc): one hook.
	got = promptBash(t, nil, `. "$1"; printf '%s,' "${PROMPT_COMMAND[@]}"`, false)
	if got != ",__vmchamp_prompt," {
		t.Errorf("PROMPT_COMMAND: %q", got)
	}
}
