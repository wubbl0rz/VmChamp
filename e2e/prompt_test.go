//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPrompt: the default prompt of the first distro's machine on vm and
// docker: user@machine in the network mode's color, root's red; a mode
// written anew shows at the next prompt of the same shell, and a mode
// changed in place (stop, setting, start) in the next login.
// vmchamp-info colors the mode on a terminal only.
func TestPrompt(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil {
					t.Skipf("/dev/kvm: %v", err)
				}
			} else if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			t0 := time.Now()
			defer func() { t.Logf("%s: %v", b, time.Since(t0).Round(time.Second)) }()
			promptStory(t, b)
		})
	}
}

// The colors of the prompt, as ${PS1@P} renders them.
const (
	promptInternet = "\x01\x1b[01;38;5;114m\x02"
	promptClosed   = "\x01\x1b[01;38;5;245m\x02"
	promptFiltered = "\x01\x1b[01;38;5;221m\x02"
	promptRoot     = "\x01\x1b[01;31m\x02root@"
)

func promptStory(t *testing.T, b string) {
	m := newMachine(t, machineOpts{backend: b, distro: cfg.distros[0], role: "prompt", network: "internet"})
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("first start: %v", time.Since(t0).Round(time.Second))
	checkUser(t, m)

	// One interactive bash (its rc files as a login over ssh): the
	// prompt, then InfoFile with another mode, the next prompt.
	ps := prompts(t, m, m.name, `printf 'P:%s\n' "${PS1@P}"
sudo sed -i 's/^network=.*/network=closed/' /etc/vmchamp/machine
printf 'P:%s\n' "${PS1@P}"
sudo sed -i 's/^network=.*/network=internet/' /etc/vmchamp/machine
`)
	if len(ps) != 2 || !strings.HasPrefix(ps[0], promptInternet) || !strings.Contains(ps[0], "@"+m.name+"\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ ") ||
		!strings.HasPrefix(ps[1], promptClosed) {
		t.Errorf("the user's prompts (internet, then closed in place): %q", ps)
	}
	if ps := prompts(t, m, m.name+".root", `printf 'P:%s\n' "${PS1@P}"`+"\n"); len(ps) != 1 || !strings.HasPrefix(ps[0], promptRoot+m.name) || !strings.HasSuffix(ps[0], "# ") {
		t.Errorf("root's prompt: %q", ps)
	}
	// A PS1 of the user's own in ~/.bashrc wins.
	m.sh(t, `cp ~/.bashrc ~/.bashrc.orig && echo "PS1='mine> '" >> ~/.bashrc`)
	if ps := prompts(t, m, m.name, `printf 'P:%s\n' "${PS1@P}"`+"\n"); len(ps) != 1 || ps[0] != "mine> " {
		t.Errorf("the user's own PS1: %q", ps)
	}
	m.sh(t, `mv ~/.bashrc.orig ~/.bashrc`)

	// vmchamp-info: the mode colored on a terminal (the suite's TERM is
	// dumb: no colors), plain in a pipe.
	if out, _ := sshRaw(t, m, []string{"-tt", m.name, "TERM=xterm-256color vmchamp-info"}, ""); !strings.Contains(out, "\x1b[01;38;5;114minternet\x1b[0m") {
		t.Errorf("vmchamp-info on a terminal: %q", out)
	}
	if out, _ := sshRaw(t, m, []string{"-tt", m.name, "TERM=xterm-256color NO_COLOR=1 vmchamp-info"}, ""); strings.Contains(out, "\x1b[01;38;5;114m") {
		t.Errorf("vmchamp-info with NO_COLOR: %q", out)
	}
	if out, _ := sshRaw(t, m, []string{m.name, "vmchamp-info"}, ""); strings.Contains(out, "\x1b") || !strings.Contains(out, "internet") {
		t.Errorf("vmchamp-info in a pipe: %q", out)
	}
	// A light terminal, as vmchamp start passes it (VMCHAMP_THEME, which
	// the machine's sshd accepts): the light colors.
	if out, _ := sshRaw(t, m, []string{"-o", "SetEnv=VMCHAMP_THEME=light", m.name, "exec bash -li"}, `printf 'P:%s\n' "${PS1@P}"`+"\nexit\n"); !strings.Contains(out, "P:\x01\x1b[01;38;5;71m\x02") {
		t.Errorf("the prompt with VMCHAMP_THEME=light: %q", out)
	}
	if out, _ := sshRaw(t, m, []string{"-tt", m.name, "TERM=xterm-256color VMCHAMP_THEME=light vmchamp-info"}, ""); !strings.Contains(out, "\x1b[01;38;5;71minternet\x1b[0m") {
		t.Errorf("vmchamp-info with VMCHAMP_THEME=light: %q", out)
	}

	// In place: internet → closed, the same machine.
	m.must(t, cmdTimeout, "stop")
	m.setSetting(t, "network", "closed")
	m.network = "closed"
	out := m.start(t, startTimeout)
	if strings.Contains(out, "creating the machine") {
		t.Errorf("a new machine for network closed:\n%s", indent(out))
	}
	if ps := prompts(t, m, m.name, `printf 'P:%s\n' "${PS1@P}"`+"\n"); len(ps) != 1 || !strings.HasPrefix(ps[0], promptClosed) {
		t.Errorf("the prompt after the change to closed: %q", ps)
	}
	if out := m.must(t, cmdTimeout, "status"); strings.Contains(out, "\x1b") || !regexp.MustCompile(`network\s+closed`).MatchString(out) {
		t.Errorf("status in a pipe:\n%q", out)
	}
	rmAndCheck(t, m)
}

// prompts runs script in an interactive bash of a login over ssh to
// host (m's entry, or its .root) and returns the P: lines, raw.
func prompts(t *testing.T, m *machine, host, script string) []string {
	t.Helper()
	out, err := sshRaw(t, m, []string{host, "exec bash -li"}, script+"exit\n")
	if err != nil {
		t.Errorf("ssh %s bash -li: %v\n%q", host, err, out)
	}
	var ps []string
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "P:"); ok {
			ps = append(ps, strings.TrimSuffix(p, "\r"))
		}
	}
	return ps
}

// sshRaw is ssh -F (m's entry) with args and stdin, its stdout as is.
func sshRaw(t testing.TB, m *machine, args []string, stdin string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", append([]string{"-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}, args...)...)
	c.Env = m.env
	c.WaitDelay = 5 * time.Second
	c.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	c.Stdout = &out
	err := c.Run()
	return out.String(), err
}
