//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestShareFiles: a vm started with a low hard limit of open files walks a
// project with more files than that. vmchamp-inoded has the guest forget
// them in time; without it the walk fails with ENFILE, and status says so.
func TestShareFiles(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	const limit, files = 80_000, 120_000
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "files"})
	for i := range files {
		dir := filepath.Join(m.dir, "many", fmt.Sprint(i/10_000), fmt.Sprint(i/100))
		if i%100 == 0 {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m.start(t, buildTimeout)
	m.must(t, cmdTimeout, "stop")
	cmd := exec.Command("sh", "-c", fmt.Sprintf(`ulimit -Sn 1024 && ulimit -Hn %d && exec "$0" start --detach --yes`, limit), live.bin)
	cmd.Dir, cmd.Env, cmd.WaitDelay = m.dir, m.env, 10*time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("start with the low limit: %v\n%s", err, out)
	}
	m.wantRunning(t, "start with the low limit", string(out))

	// find reads each inode for -size.
	walk := func() string {
		out, _ := m.ssh(t, 5*time.Minute, "find /work/many -type f -size -1 2>/tmp/err | wc -l; grep -c 'Too many open files in system' /tmp/err")
		return strings.Join(strings.Fields(out), " ")
	}
	status := func() bool { return strings.Contains(m.must(t, cmdTimeout, "status"), "Too many open files in system") }
	for i := range 3 {
		if got := walk(); got != fmt.Sprintf("%d 0", files) {
			t.Fatalf("walk %d: files and errors %q\n%s", i+1, got, m.sh(t, "sudo journalctl -u vmchamp-inoded --no-pager"))
		}
	}
	if log := m.sh(t, "sudo journalctl -u vmchamp-inoded --no-pager"); !strings.Contains(log, "after dropping") {
		t.Errorf("vmchamp-inoded dropped nothing:\n%s", log)
	}
	if status() {
		t.Error("status warns, though no share ran out of open files")
	}

	// Without it: the bug, and what status says about it.
	m.sh(t, "sudo systemctl stop vmchamp-inoded")
	if got := walk(); strings.HasSuffix(got, " 0") {
		t.Errorf("without vmchamp-inoded: files and errors %q, want errors (does this test still test anything?)", got)
	}
	if !status() {
		t.Error("a share ran out of open files, status does not say so")
	}
	m.sh(t, "sudo systemctl start vmchamp-inoded")
	waitUntil(t, 20*time.Second, "/work back", func() (bool, string) {
		out, err := m.ssh(t, sshTimeout, "ls /work/many/11")
		return err == nil, out
	})
}
