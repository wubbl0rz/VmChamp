//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// shareModes (virtiofsd's musl chmod, upstream 81d26c5): mode changes
// in every form (probe chmods: chmod, fchmodat, fchmod on an fd and on
// an O_PATH one, through /proc/self/fd, setuid bits, a write and a
// truncate of a setuid file; on a file, a dir, a fifo, a unix socket, a
// symlink) under /work and the home, as the user and as root, and
// setfacl where the machine has it, leave every virtiofsd of the vm m
// running (its seccomp filter kills it at a call it does not allow, and
// the share is gone), and both shares work after: a file written in the
// machine is read on the host.
func shareModes(t *testing.T, m *machine) {
	installProbe(t, m)
	pids, _ := filepath.Glob(filepath.Join(m.runtimeDir(), "virtiofsd-*.pid"))
	if len(pids) == 0 {
		t.Fatalf("no virtiofsd pidfile in %s", m.runtimeDir())
	}
	alive := func() []string {
		var dead []string
		for _, p := range pids {
			if pid := m.pidOf(filepath.Base(p)); !pidAlive(pid) {
				dead = append(dead, filepath.Base(p))
			}
		}
		return dead
	}
	if dead := alive(); len(dead) > 0 {
		t.Fatalf("before: %v not running", dead)
	}
	home := strings.TrimSpace(m.sh(t, "echo $HOME"))
	defer m.ssh(t, sshTimeout, "sudo rm -rf /work/.e2e-modes "+home+"/.e2e-modes")
	for _, dir := range []string{"/work/.e2e-modes", home + "/.e2e-modes"} {
		for who, sub := range map[string]string{"": "user", "sudo ": "root"} {
			out, err := m.ssh(t, sshTimeout, who+"/work/probe chmods "+dir+"/"+sub)
			t.Logf("%sprobe chmods %s:\n%s", who, dir, indent(out))
			if err != nil {
				t.Errorf("%sprobe chmods %s: %v", who, dir, err)
			}
		}
	}
	out, _ := m.ssh(t, sshTimeout, "f=/work/.e2e-modes/acl; touch $f; if command -v setfacl >/dev/null; then setfacl -m u:root:r $f; echo setfacl=$?; else echo no setfacl; fi 2>&1")
	t.Logf("setfacl: %s", strings.TrimSpace(out))
	if dead := alive(); len(dead) > 0 {
		var logs []string
		for _, p := range pids {
			l := strings.TrimSuffix(p, ".pid") + ".log"
			b, _ := os.ReadFile(l)
			logs = append(logs, filepath.Base(l)+":\n"+indent(tail(string(b), 20)))
		}
		t.Fatalf("after the mode changes: %v gone (a seccomp kill?)\n%s", dead, strings.Join(logs, "\n"))
	}
	for _, dir := range []string{"/work", home} {
		out, err := m.ssh(t, sshTimeout, "echo modes-ok > "+dir+"/.e2e-modes-ok && cat "+dir+"/.e2e-modes-ok && rm "+dir+"/.e2e-modes-ok")
		if err != nil || strings.TrimSpace(out) != "modes-ok" {
			t.Errorf("%s after the mode changes: %v %q", dir, err, out)
		}
	}
	// The host sees what the machine writes to /work.
	m.sh(t, "echo host-sees > /work/.e2e-modes/seen")
	if b, err := os.ReadFile(filepath.Join(m.dir, ".e2e-modes", "seen")); err != nil || string(b) != "host-sees\n" {
		t.Errorf("on the host: %v %q", err, b)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(filepath.Join(m.dir, ".e2e-modes", "user", "f"), &st); err == nil {
		t.Logf("on the host: user/f mode %o", st.Mode&0o7777)
	}
}
