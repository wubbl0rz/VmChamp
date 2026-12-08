//go:build vmlive

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPinAudit: audit fix pack 6, part B, live on vm and docker (the
// first distro), one machine each, its project reached through a
// symlink of the user's:
//
//   - VM-F3: the machine's ssh host key is the one vmchamp made and
//     pinned: the entry says StrictHostKeyChecking yes with the
//     machine's own known_hosts (0600), whose key is the machine's.
//     Root in the machine swaps its host key: ssh NAME.vmchamp is refused
//     ("Host key verification failed"), and on vm so is vmchamp's own
//     ssh (start's setup: "another ssh host key"); a vm's next boot
//     puts the pinned key back. A machine made anew (rm, start) has a
//     new key, which ssh takes without a prompt.
//   - The project dir through an O_NOFOLLOW dir fd (fix pack 3's
//     later): a project reached through the user's own symlink works
//     (/work is the real dir); a part of the recorded real path swapped
//     for a symlink between starts is refused, as is the user's link
//     leading elsewhere, before anything boots; put back, it starts.
func TestPinAudit(t *testing.T) {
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
			pinStory(t, b)
		})
	}
}

// pinPaths: the project's real dir (realBase/<name>) and the user's link
// to realBase (link), through which the project is reached.
type pinPaths struct{ realBase, link, other string }

func pinStory(t *testing.T, backend string) {
	deadline := time.Now().Add(cfg.distroTO)
	m := newMachine(t, machineOpts{backend: backend, distro: cfg.distros[0], role: "pin"})
	pp := pinPaths{
		realBase: filepath.Join(live.root, "pinreal-"+backend),
		link:     filepath.Join(live.root, "pinlink-"+backend),
		other:    filepath.Join(live.root, "pinother-"+backend),
	}
	relocate(t, m, pp)
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start through a link", func(t *testing.T) {
		out := m.start(t, buildTimeout)
		t.Logf("start:\n%s", indent(tail(out, 4)))
		m.sh(t, "echo from-the-machine > /work/pinned")
		real := filepath.Join(pp.realBase, m.name, "pinned")
		if b, err := os.ReadFile(real); err != nil || strings.TrimSpace(string(b)) != "from-the-machine" {
			t.Errorf("/work is not the real dir %s: %q %v", filepath.Dir(real), b, err)
		}
	}) {
		return
	}
	var pinned string
	st.step("host key pinned", func(t *testing.T) { pinned = hostKeyPinned(t, m) })
	st.check("host key swapped in the machine", func(t *testing.T) { hostKeySwapped(t, m, pinned) })
	st.check("project path swapped", func(t *testing.T) { projectSwapped(t, m, pp) })
	st.check("made anew: a new key, no prompt", func(t *testing.T) {
		out, err := rmTerminal(m, 3*time.Minute, "rm")
		if err != nil {
			t.Fatalf("rm: %v\n%s", err, indent(out))
		}
		// rm takes the settings: as setup wrote them.
		if err := os.WriteFile(m.settingsFile(), []byte(m.settings()), 0o644); err != nil {
			t.Fatal(err)
		}
		m.start(t, startTimeout)
		if again := hostKeyPinned(t, m); again == pinned {
			t.Errorf("the machine made anew has the old host key")
		}
	})
}

// relocate makes m's project dir <realBase>/<name>, reached through the
// user's link: <link>/<name>, link -> realBase.
func relocate(t *testing.T, m *machine, pp pinPaths) {
	t.Helper()
	os.Remove(m.settingsFile())
	os.RemoveAll(m.dir)
	if err := os.MkdirAll(filepath.Join(pp.realBase, m.name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pp.realBase, pp.link); err != nil {
		t.Fatal(err)
	}
	m.dir = filepath.Join(pp.link, m.name)
	m.key = keyOf(m.name, m.dir)
	// As a shell that cd'd through the link has it: Getwd takes $PWD.
	m.env = append(m.env, "PWD="+m.dir)
	if err := os.WriteFile(m.settingsFile(), []byte(m.settings()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// hostKeyPinned checks the entry pins the host key and the machine has
// it; the pinned key (known_hosts' "ssh-ed25519 AAAA...").
func hostKeyPinned(t *testing.T, m *machine) string {
	t.Helper()
	known := filepath.Join(filepath.Dir(m.sshConf()), m.name+".known_hosts")
	fi, err := os.Stat(known)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("%s: mode %v", known, fi.Mode().Perm())
	}
	b, _ := os.ReadFile(known)
	f := strings.Fields(string(b))
	if len(f) != 3 || f[0] != m.vmName() || f[1] != "ssh-ed25519" {
		t.Fatalf("%s: %q", known, b)
	}
	key := f[1] + " " + f[2]
	g, err := exec.Command("ssh", "-G", "-F", m.sshConf(), m.alias()).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\nstricthostkeychecking true\n", "\nuserknownhostsfile " + known + "\n", "\nhostkeyalias " + m.vmName() + "\n", "\nglobalknownhostsfile /dev/null\n"} {
		if !strings.Contains(string(g), want) {
			t.Errorf("ssh -G %s lacks %q", m.name, strings.TrimSpace(want))
		}
	}
	if have := strings.TrimSpace(m.sh(t, "cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub")); have != key {
		t.Errorf("the machine's host key %q, pinned %q", have, key)
	}
	return key
}

// restartSSHD makes the machine's sshd take its key files anew.
const restartSSHD = `for u in ssh sshd; do systemctl try-restart $u.service 2>/dev/null; done; true`

// hostKeySwapped: root in the machine makes itself another host key.
func hostKeySwapped(t *testing.T, m *machine, pinned string) {
	const k = "/etc/ssh/ssh_host_ed25519_key"
	m.sh(t, "sudo sh -c "+shellQuote("cp -p "+k+" /root/pinned.key && rm -f "+k+" "+k+".pub && ssh-keygen -q -t ed25519 -N '' -f "+k+" && "+restartSSHD))
	out, err := m.ssh(t, sshTimeout, "true")
	if err == nil || !strings.Contains(out, "Host key verification failed") {
		t.Fatalf("ssh to the swapped key: %v\n%s", err, indent(out))
	}
	t.Logf("ssh refused: %s", strings.TrimSpace(tail(out, 2)))
	if m.backend == "vm" {
		// vmchamp's own ssh (setup over ssh as root).
		out, err := m.run(t, startTimeout, "start", "--detach")
		// Refused, naming the machine and the host key (the words:
		// internal/engine/sshexec_test.go).
		wantRefused(t, "start on the swapped key", out, err, m.vmName(), "host key")
		// The next boot brings the pinned key back.
		m.must(t, cmdTimeout, "stop")
		m.start(t, startTimeout)
	} else {
		// A container keeps the key it has; put back by the engine.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, "docker", "exec", m.vmName(), "sh", "-c", "mv -f /root/pinned.key "+k+" && ssh-keygen -y -f "+k+" > "+k+".pub && "+restartSSHD)
		c.Env = m.env
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("docker exec: %v\n%s", err, out)
		}
	}
	if have := strings.TrimSpace(m.sh(t, "cut -d' ' -f1,2 "+k+".pub")); have != pinned {
		t.Errorf("after: the machine's host key %q, pinned %q", have, pinned)
	}
}

// projectSwapped: between starts, a part of the recorded real path
// swapped for a symlink (what a writer of realBase's parent could do),
// and the user's own link leading elsewhere: start refuses before
// anything boots; put back, it starts.
func projectSwapped(t *testing.T, m *machine, pp pinPaths) {
	m.must(t, cmdTimeout, "stop")
	if err := os.MkdirAll(filepath.Join(pp.other, m.name), 0o755); err != nil {
		t.Fatal(err)
	}
	refused := func(what string) {
		t.Helper()
		out, err := m.run(t, startTimeout, "start", "--detach")
		// Refused, naming where the path leads now and how to start
		// anew (the words: cmd/vmchamp/projectreal_test.go); the
		// stopped machine stays stopped.
		wantRefused(t, what+": start", out, err, filepath.Join(pp.other, m.name), "vmchamp rm "+m.name)
		if st := m.statusJSON(t); st.State != "stopped" {
			t.Errorf("%s: start went on: the machine is %q", what, st.State)
		}
	}
	// A part of the real path swapped for a link.
	if err := os.Rename(pp.realBase, pp.realBase+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pp.other, pp.realBase); err != nil {
		t.Fatal(err)
	}
	refused("a part swapped for a link")
	os.Remove(pp.realBase)
	if err := os.Rename(pp.realBase+".moved", pp.realBase); err != nil {
		t.Fatal(err)
	}
	// The user's link now leading elsewhere.
	os.Remove(pp.link)
	if err := os.Symlink(pp.other, pp.link); err != nil {
		t.Fatal(err)
	}
	refused("the user's link elsewhere")
	os.Remove(pp.link)
	if err := os.Symlink(pp.realBase, pp.link); err != nil {
		t.Fatal(err)
	}
	m.start(t, startTimeout)
	if out := m.sh(t, "cat /work/pinned"); strings.TrimSpace(out) != "from-the-machine" {
		t.Errorf("/work after: %q", out)
	}
}

// keyOf is what names the files of the project name in dir (as
// newMachine's).
func keyOf(name, dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return name + "-" + hex.EncodeToString(sum[:4])
}

// shellQuote is s in single quotes for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
