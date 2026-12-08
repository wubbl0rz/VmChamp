//go:build vmlive

package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestNoSudo is setting sudo=false on each backend (Debian): the feature
// docker is refused (group docker is root); with a user's feature the
// machine starts, and the user has no way to root: sudo fails, su
// takes no password (root's is "*"), no setuid or setgid program is
// left but plan.SetuidKeep's, the user is in none of the root groups,
// no sudoers file of vmchamp's is left; vmchamp-info says sudo no and
// lists the features available via setup; ssh root.NAME.vmchamp is root; a
// container runs with no_new_privs. Then the feature podman too (a new
// machine): its fusermount3 loses the setuid bit as well, newuidmap
// keeps what it needs, and a container allows user namespaces and
// setuid helpers (podman unshare works, but on a rootless engine).
// Then sudo=true again: a new machine (in a terminal, yes to the
// replace question) where sudo works.
// The backends at once.
func TestNoSudo(t *testing.T) {
	userFeatureFile(t, "nstree", "summary = \"tree\"\npackages = { default = [\"tree\"] }\n")
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			t.Parallel()
			noSudoStory(t, b, plan.Debian)
		})
	}
}

func noSudoStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "ns"})
	m.setSetting(t, "sudo", "false")

	// docker: refused before anything is built.
	m.setSetting(t, "features", "docker")
	t0 := time.Now()
	out, err := m.run(t, cmdTimeout, "start", "--detach")
	// Refused naming the feature and its group (the words:
	// internal/settings/sudo_test.go), and no machine made.
	wantRefused(t, "features=docker with sudo=false", out, err, "docker", "group docker")
	if st := m.statusJSON(t); st.State != "none" {
		t.Errorf("features=docker with sudo=false: the machine is %q, want none made", st.State)
	}
	t.Logf("%s: docker refused in %v", b, time.Since(t0).Round(100*time.Millisecond))

	m.setSetting(t, "features", "nstree")
	t0 = time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: first start with sudo=false (layer) %v", b, time.Since(t0).Round(100*time.Millisecond))

	checks := []struct{ what, cmd, want string }{
		{"the feature", "tree --version", "tree v"},
		{"sudo fails", "sudo -n true 2>&1; echo exit=$?", "exit=1"},
		{"su fails", "su -c true root </dev/null 2>&1; echo exit=$?", "exit=1"},
		{"no setuid helpers", "find -L /usr/bin/sudo /usr/bin/sudoedit /usr/bin/su /usr/bin/passwd /usr/bin/mount -perm /6000 | wc -l; stat -c %A /usr/bin/sudo", "0\n-rwxr-xr-x"},
		{"no sudoers of vmchamp's", "ls /etc/sudoers.d/ 2>&1 | grep vmchamp; echo none", "none"},
		{"logins open", "test -e /run/nologin && echo nologin || echo open", "open"},
	}
	for _, c := range checks {
		if got := m.sh(t, c.cmd); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q gave\n%s\nwant %q", c.what, c.cmd, indent(got), c.want)
		}
	}
	// What vmchamp-info says of it (its text: internal/guest's tests).
	if in := m.infoJSON(t); in.Sudo || len(in.Available) == 0 {
		t.Errorf("vmchamp-info --json: sudo %v, features available %q; want no sudo and some features", in.Sudo, in.Available)
	}
	t.Logf("%s: ping without setuid helpers: %s", b, strings.TrimSpace(m.sh(t, "ping -c1 -W3 1.1.1.1 >/dev/null 2>&1 && echo ok || echo fails; mkdir -p ~/x && cd ~/x && git init -q && echo git-ok")))
	if got := m.sh(t, "id -nG"); slices.ContainsFunc(strings.Fields(got), func(g string) bool { return slices.Contains(plan.RootGroups, g) }) {
		t.Errorf("the user is in a root group: %s", got)
	}
	if out, err := sshAs(t, m, m.rootAlias(), "id -u; getent shadow root | cut -d: -f2"); err != nil || strings.Fields(out)[0] != "0" || strings.Fields(out)[1] != "*" {
		t.Errorf("ssh %s: %v\n%s", m.rootAlias(), err, indent(out))
	}
	if out := m.sh(t, setuidLeft); strings.Contains(out, "left: ") || !strings.Contains(out, "done") {
		t.Errorf("setuid programs left:\n%s", indent(out))
	}
	if b != "vm" {
		// No setuid helper is needed: none raises anything; nor user
		// namespaces.
		if got := m.sh(t, "grep NoNewPrivs /proc/self/status; unshare -Ur true 2>&1; echo exit=$?"); !strings.Contains(got, "NoNewPrivs:\t1") || !strings.Contains(got, "exit=1") {
			t.Errorf("no_new_privs, user namespaces:\n%s", indent(got))
		}
		if out := m.must(t, cmdTimeout, "status"); !hasWords(out, "no-new-privileges") {
			t.Errorf("status:\n%s", indent(out))
		}
	}

	// A feature's setuid programs: podman brings fusermount3 (fuse3).
	// On a rootless Podman engine start refuses it before any build
	// (settings.NestedContainersMisfit).
	m.setSetting(t, "features", "nstree,podman")
	m.must(t, cmdTimeout, "stop")
	if info, _ := engineCmd(b, 30*time.Second, "info", "--format", "{{json .SecurityOptions}}"); b != "vm" && strings.Contains(info, "rootless") {
		// Refused naming the feature and the engine (the words:
		// internal/settings/sudo_test.go); the machine stays stopped.
		out, err := m.run(t, time.Minute, "start", "--detach")
		wantRefused(t, "podman on a rootless engine", out, err, "podman", "rootless")
		if st := m.statusJSON(t); st.State != "stopped" {
			t.Errorf("podman on a rootless engine: the machine is %q, want stopped", st.State)
		}
		m.setSetting(t, "features", "nstree")
	} else {
		t0 = time.Now()
		termStart(t, m, "start")
		t.Logf("%s: the machine with podman, sudo=false %v", b, time.Since(t0).Round(100*time.Millisecond))
		out = m.sh(t, "dpkg -s fuse3 >/dev/null 2>&1 && echo has-fuse3; stat -c %A /usr/bin/fusermount3; "+setuidLeft)
		if !strings.Contains(out, "has-fuse3") || !strings.Contains(out, "-rwxr-xr-x\n") || strings.Contains(out, "left: ") || !strings.Contains(out, "done") {
			t.Errorf("setuid programs with podman:\n%s", indent(out))
		}
		if b != "vm" {
			got := m.sh(t, "grep NoNewPrivs /proc/self/status; unshare -Ur id -u 2>&1")
			if !strings.Contains(got, "NoNewPrivs:\t0") || !strings.Contains(got, "\n0\n") {
				t.Errorf("podman: no_new_privs off, user namespaces on:\n%s", indent(got))
			}
			if in := m.infoJSON(t); in.UserNS == nil || !*in.UserNS {
				t.Errorf("podman: vmchamp-info --json userns %v, want true", in.UserNS)
			}
		}
		if got, err := m.ssh(t, 2*time.Minute, "podman unshare id -u 2>/dev/null"); err != nil || strings.TrimSpace(got) != "0" {
			t.Errorf("podman unshare: %v\n%s", err, indent(got))
		}
	}

	// sudo again: a new machine, then sudo works.
	m.setSetting(t, "sudo", "true")
	m.must(t, cmdTimeout, "stop")
	// Without a terminal start does not pick an answer: it refuses,
	// naming --yes; the machine stays stopped, outdated by sudo.
	out, err = m.run(t, startTimeout, "start", "--detach")
	wantRefused(t, "start without a terminal, sudo changed", out, err, "--yes")
	if st := m.statusJSON(t); st.State != "stopped" || !hasWords(strings.Join(st.Outdated, "\n"), "sudo") {
		t.Errorf("start without a terminal, sudo changed: %s, outdated %q:\n%s", st.State, st.Outdated, indent(out))
	}
	t0 = time.Now()
	termStart(t, m, "start")
	t.Logf("%s: the new machine with sudo %v", b, time.Since(t0).Round(100*time.Millisecond))
	if got := m.sh(t, "sudo -n true && echo sudo-ok"); !strings.Contains(got, "sudo-ok") {
		t.Errorf("sudo=true again:\n%s", indent(got))
	}
	if in := m.infoJSON(t); !in.Sudo {
		t.Error("sudo=true again: vmchamp-info --json sudo false")
	}
}

// setuidLeft lists the setuid and setgid programs on the machine's own
// disk (not rootless Podman's storage) but plan.SetuidKeep's, then
// "done": with sudo no there are none (no "left: " line).
const setuidLeft = `find / -xdev -path /var/lib/vmchamp-podman -prune -o -type f -perm /6000 -print 2>/dev/null | ` +
	`grep -v -e dbus-daemon-launch-helper -e /usr/bin/ssh-agent -e /utempter/utempter -e /usr/bin/newuidmap -e /usr/bin/newgidmap | sed 's/^/left: /'; echo done`

// termStart runs vmchamp args (start ...) in a terminal, answers yes to
// the replace question, and leaves the ssh session start ends in; it
// returns what the terminal showed.
func termStart(t testing.TB, m *machine, args ...string) string {
	t.Helper()
	tm := m.startTerm(t, 30*time.Minute, args...)
	tm.expect(t, 30*time.Minute, `Replace\b.*\[y/N\]`) // the replace question, by its keyword
	tm.send("y\r")
	tm.expect(t, 15*time.Minute, readyRe(m.name))
	tm.expect(t, time.Minute, `[$#] *$|\$ `)
	tm.send("exit\r")
	if err := tm.wait(time.Minute); err != nil {
		t.Errorf("%s in a terminal: %v\n%s", strings.Join(args, " "), err, indent(tail(tm.text(), 20)))
	}
	return tm.text()
}
