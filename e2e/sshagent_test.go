//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestOwnSSHAgent: vmchamp's own ssh agent (vmchamp auth ssh) on each
// backend of the run, throwaway keys only:
//   - the machine sees only the keys it was given, by name, never the
//     host's own agent (also with SSH_AUTH_SOCK set on the host) and also
//     without any agent on the host (IdentityAgent);
//   - vmchamp-info names them; it signs for git with a key without confirm;
//   - a key with confirm asks: the notice (the fake notification server)
//     has two code words; wrong twice denies, the words allow once,
//     10m and the words allow that key for a while without asking;
//   - adding or removing keys from the machine is refused;
//   - auth ssh rm takes a key away at once; after unload, start loads
//     the machine's keys again;
//   - the bridge's log has a line per use.
func TestOwnSSHAgent(t *testing.T) {
	if _, err := exec.LookPath("ssh-agent"); err != nil {
		t.Skip("no ssh-agent")
	}
	for _, b := range cfg.backends {
		t.Run(b, func(t *testing.T) {
			if b == "vm" && syscall.Access("/dev/kvm", 6) != nil { // R_OK|W_OK
				t.Skip("/dev/kvm not usable")
			}
			testOwnSSHAgent(t, b)
		})
	}
}

func testOwnSSHAgent(t *testing.T, backend string) {
	m := newMachine(t, machineOpts{backend: backend, distro: plan.Debian, role: "sa"})
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
		return
	}
	keys := filepath.Join(live.root, "sa-keys-"+m.name)
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"github", "signing", "decoy"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "sa-"+k, "-f", filepath.Join(keys, k)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v %s", err, out)
		}
	}
	// The host's "own" agent, with a key the machine must never see.
	decoy := filepath.Join(keys, "decoy.sock")
	agent := exec.Command("ssh-agent", "-D", "-a", decoy)
	if err := agent.Start(); err != nil {
		t.Fatalf("ssh-agent: %v", err)
	}
	defer func() { agent.Process.Kill(); agent.Wait() }()
	waitUntil(t, 10*time.Second, "the decoy agent's socket", func() (bool, string) {
		_, err := os.Stat(decoy)
		return err == nil, ""
	})
	add := exec.Command("ssh-add", filepath.Join(keys, "decoy"))
	add.Env = append(os.Environ(), "SSH_AUTH_SOCK="+decoy)
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("ssh-add decoy: %v %s", err, out)
	}
	// vmchamp's agent goes at the end, as a reboot would take it.
	// Key names are the host's (one setup for the run): one pair per backend.
	gh, sg := "github-"+backend, "signing-"+backend
	defer killOwnAgent(t, m)

	if !st.step("auth ssh add", func(t *testing.T) {
		m.must(t, startTimeout, "auth", "ssh", "add", "--name", gh, filepath.Join(keys, "github"))
		m.must(t, startTimeout, "auth", "ssh", "add", "--confirm", "--name", sg, filepath.Join(keys, "signing"))
		m.start(t, startTimeout)
	}) {
		return
	}

	st.check("only its keys, by name", func(t *testing.T) {
		for _, env := range [][]string{nil, {"SSH_AUTH_SOCK=" + decoy}} {
			out := sshWith(t, m, env, "ssh-add -l")
			if !strings.Contains(out, " "+gh+" (ED25519)") || !strings.Contains(out, " "+sg+" (ED25519)") || strings.Contains(out, "decoy") {
				t.Errorf("host env %q: ssh-add -l:\n%s", env, indent(out))
			}
		}
		if in := m.infoJSON(t); !slices.Equal(in.SSHKeys, []string{gh, sg}) {
			t.Errorf("vmchamp-info ssh_keys: %q", in.SSHKeys)
		}
	})

	st.check("git signing without confirm", func(t *testing.T) {
		if out := m.sh(t, signWith(gh)); !strings.Contains(out, "sign=0") {
			t.Errorf("sign:\n%s", indent(out))
		}
	})

	st.check("confirm with code words", func(t *testing.T) {
		code := regexp.MustCompile(`allow with:(?:\s|\\n)vmchamp-confirm ([a-z]+-[a-z]+)`)
		// ask signs with signing in the background and is its code, from
		// the notice the fake server got after the ones before.
		ask := func() (string, <-chan string) {
			before := len(code.FindAllStringSubmatch(notifications(), -1))
			done := make(chan string, 1)
			go func() {
				out, _ := m.ssh(t, sshTimeout, signWith(sg))
				done <- out
			}()
			var c string
			waitUntil(t, 30*time.Second, "the question's notice", func() (bool, string) {
				all := code.FindAllStringSubmatch(notifications(), -1)
				if len(all) > before {
					c = all[len(all)-1][1]
				}
				return c != "", notifications()
			})
			return c, done
		}
		c, done := ask()
		out := m.sh(t, "vmchamp-confirm wrong-words; vmchamp-confirm "+strings.Replace(c, "-", "-x", 1)+"; true")
		if !strings.Contains(out, "one more try") || !strings.Contains(out, "denied") {
			t.Errorf("wrong twice:\n%s", indent(out))
		}
		if out := <-done; strings.Contains(out, "sign=0") {
			t.Errorf("signed after a deny:\n%s", indent(out))
		}

		c, done = ask()
		if out := m.sh(t, "vmchamp-confirm "+c); !strings.Contains(out, "allowed") {
			t.Errorf("right words:\n%s", indent(out))
		}
		if out := <-done; !strings.Contains(out, "sign=0") {
			t.Errorf("not signed after allow:\n%s", indent(out))
		}

		// One terminal: the asking command ended (^C) before the words;
		// they count for the next run, once, without a new question.
		before := len(code.FindAllString(notifications(), -1))
		m.ssh(t, sshTimeout, "timeout -s INT 10 sh -c "+shellQuote(signWith(sg)))
		all := code.FindAllStringSubmatch(notifications(), -1)
		if len(all) != before+1 {
			t.Fatalf("the command that was ended: %d questions, want one more than %d\n%s", len(all), before, indent(notifications()))
		}
		if out := m.sh(t, "vmchamp-confirm "+all[len(all)-1][1]); !strings.Contains(out, "run the command again") {
			t.Errorf("the words after the command ended:\n%s", indent(out))
		}
		if out := m.sh(t, signWith(sg)); !strings.Contains(out, "sign=0") || len(code.FindAllString(notifications(), -1)) != before+1 {
			t.Errorf("run again: asked again or not signed:\n%s", indent(out))
		}

		c, done = ask()
		if out := m.sh(t, "vmchamp-confirm 10m "+c); !strings.Contains(out, "allowed for 10 minutes") {
			t.Errorf("10m and words:\n%s", indent(out))
		}
		if out := <-done; !strings.Contains(out, "sign=0") {
			t.Errorf("not signed after 10m:\n%s", indent(out))
		}
		n := len(code.FindAllString(notifications(), -1))
		if out := m.sh(t, signWith(sg)); !strings.Contains(out, "sign=0") || len(code.FindAllString(notifications(), -1)) != n {
			t.Errorf("within 10m: asked again or not signed:\n%s", indent(out))
		}
	})

	st.check("the machine cannot add or remove keys", func(t *testing.T) {
		out, _ := m.ssh(t, sshTimeout, `ssh-keygen -q -t ed25519 -N "" -f /tmp/x >/dev/null 2>&1; ssh-add /tmp/x; ssh-add -D; ssh-add -l`)
		if !strings.Contains(out, "agent refused operation") || !strings.Contains(out, " "+gh+" (ED25519)") || strings.Count(out, "(ED25519)") != 2 {
			t.Errorf("add/remove:\n%s", indent(out))
		}
	})

	st.check("rm, unload, start loads", func(t *testing.T) {
		m.must(t, startTimeout, "auth", "ssh", "rm", gh)
		if out := m.sh(t, "ssh-add -l"); strings.Contains(out, gh) || !strings.Contains(out, sg) {
			t.Errorf("after rm:\n%s", indent(out))
		}
		m.must(t, startTimeout, "auth", "ssh", "unload")
		if out := m.start(t, startTimeout); !strings.Contains(out, "loaded key "+sg) {
			t.Errorf("start did not load:\n%s", indent(out))
		}
		if out := m.sh(t, "ssh-add -l"); !strings.Contains(out, " "+sg+" (ED25519)") {
			t.Errorf("after start:\n%s", indent(out))
		}
	})

	st.check("a line per use in the bridge's log", func(t *testing.T) {
		b, _ := os.ReadFile(m.bridgeLogPath())
		for _, want := range []string{"sign a git commit or tag with " + gh + " · signed", "with " + sg + " · denied", "with " + sg + " · signed"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("bridge log lacks %q:\n%s", want, indent(string(b)))
			}
		}
	})
}

// signWith signs a file for git in the machine with its key named name;
// the output ends with sign=EXIT.
func signWith(name string) string {
	return `ssh-add -L | grep ' ` + name + `$' > /tmp/` + name + `.pub; echo hi > /tmp/` + name + `.msg; rm -f /tmp/` + name + `.msg.sig; ` +
		`ssh-keygen -Y sign -n git -f /tmp/` + name + `.pub /tmp/` + name + `.msg >/dev/null 2>&1; echo "sign=$?"`
}

// sshWith is m.ssh with env added on the host.
func sshWith(t testing.TB, m *machine, env []string, cmd string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.alias(), cmd)
	c.Env = append(append([]string{}, m.env...), env...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh %s %q: %v\n%s", m.alias(), cmd, err, indent(string(out)))
	}
	return clean(string(out))
}

// killOwnAgent ends vmchamp's ssh-agent of the run (its pid file beside
// the socket auth ssh names).
func killOwnAgent(t testing.TB, m *machine) {
	out, _ := m.run(t, startTimeout, "auth", "ssh")
	sock := regexp.MustCompile(`\S+/auth/ssh/agent\.sock`).FindString(out)
	if sock == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(sock), "agent.pid"))
	if err != nil {
		return
	}
	pid := strings.TrimSpace(string(b))
	if cmd, _ := os.ReadFile("/proc/" + pid + "/cmdline"); strings.HasPrefix(string(cmd), "ssh-agent\x00") {
		exec.Command("kill", pid).Run()
	}
}
