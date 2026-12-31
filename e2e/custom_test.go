//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestCustom is a project's custom setup on vm and docker (Debian):
// run_layer installs a package and records its environment into the
// project's layer (no /work, no home, HOME a temp dir); run_user
// records its own as the user in the home, with /work, at the first
// start only. A stop and start runs nothing again; a changed run_user
// runs at the next start without a new machine; a failing one is a
// warning and runs again; a changed run_layer makes the machine
// outdated (a running one is kept, the warning says why), stop and
// start --recreate make it anew with the new layer. vmchamp-info, status
// and logs --custom show it; run_layer writing into /root fails the
// start; rm removes the file. The backends at once.
func TestCustom(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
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
			customStory(t, b)
		})
	}
}

// customScript is a custom setup: run_layer installs tree and records
// what it saw as mark (in /etc/custom-layer), run_user appends to
// ~/custom-user what it saw and exits with userExit.
func customScript(mark, userExit string) string {
	return `#!/bin/sh
# a test's custom setup
run_layer() {
	apt-get update >/dev/null
	apt-get install -y tree >/dev/null
	{
		echo "mark=` + mark + `"
		echo "stage=$VMCHAMP_STAGE family=$VMCHAMP_FAMILY pkg=$VMCHAMP_PKG kind=$VMCHAMP_KIND"
		echo "user=$VMCHAMP_USER sudo=$VMCHAMP_SUDO project=$VMCHAMP_PROJECT id=$ID"
		echo "whoami=$(id -un) pwd=$(pwd) work=$(test -e /work/.vmchamp-custom-probe && echo yes || echo no)"
		case $HOME in /home/*|/root) echo "home=bad $HOME" ;; *) echo "home=temp" ;; esac
	} > /etc/custom-layer
}

run_user() {
	{
		echo "ran stage=$VMCHAMP_STAGE whoami=$(id -un) pwd=$(pwd) home=$HOME"
		echo "work=$(test -e /work/.vmchamp-custom-probe && echo yes || echo no) kind=$VMCHAMP_KIND"
	} >> "$HOME/custom-user"
	exit ` + userExit + `
}
`
}

func customStory(t *testing.T, b string) {
	m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "cu"})
	file := filepath.Join(m.config, "vmchamp", "projects", m.key+".custom.sh")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(m.dir, ".vmchamp-custom-probe"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	kind := map[string]string{"vm": "vm", "docker": "container"}[b]
	runs := func() int {
		t.Helper()
		return strings.Count(m.sh(t, "cat ~/custom-user 2>/dev/null; true"), "ran stage=")
	}

	// First start: the layer, run_user once.
	write(customScript("one", "0"))
	t0 := time.Now()
	out := m.start(t, buildTimeout)
	t.Logf("%s: first start with a custom setup %v", b, time.Since(t0).Round(100*time.Millisecond))
	for _, want := range []string{"running the run_layer of the custom setup", "running the run_user of the custom setup"} {
		if !strings.Contains(out, want) {
			t.Errorf("first start: no %q in\n%s", want, indent(out))
		}
	}
	layer := m.sh(t, "cat /etc/custom-layer; tree --version")
	for _, want := range []string{
		"mark=one", "stage=layer family=debian pkg=apt kind=" + kind,
		"sudo=yes project=" + m.name + " id=debian", "whoami=root pwd=/ work=no", "home=temp", "tree v",
	} {
		if !strings.Contains(layer, want) {
			t.Errorf("run_layer: no %q in\n%s", want, indent(layer))
		}
	}
	user := m.sh(t, "cat ~/custom-user")
	who := strings.Fields(m.sh(t, `echo "$(id -un) $HOME"`))
	if len(who) != 2 {
		t.Fatalf("id: %q", who)
	}
	for _, want := range []string{"ran stage=user whoami=" + who[0], "pwd=" + who[1] + " home=" + who[1], "work=yes kind=" + kind} {
		if !strings.Contains(user, want) {
			t.Errorf("run_user: no %q in\n%s", want, indent(user))
		}
	}
	if n := runs(); n != 1 {
		t.Errorf("run_user ran %d times, want 1", n)
	}
	if in := m.infoJSON(t); in.Custom != "/etc/vmchamp/custom.sh" || in.CustomUser != "done" {
		t.Errorf("vmchamp-info: custom %q, run_user %q", in.Custom, in.CustomUser)
	}
	if mode := strings.TrimSpace(m.sh(t, "stat -c '%U %a' /etc/vmchamp/custom.sh")); mode != "root 444" && mode != "root 644" {
		t.Errorf("custom.sh in the machine: %q", mode)
	}
	if st := m.must(t, cmdTimeout, "status"); !hasWords(st, "run_layer", "run_user", "done") {
		t.Errorf("status:\n%s", indent(st))
	}
	if lg := m.must(t, cmdTimeout, "logs", "--custom"); !strings.Contains(lg, "run_layer (layer build)") || !strings.Contains(lg, "=== ") {
		t.Errorf("logs --custom:\n%s", indent(lg))
	}

	// Stopped and started: nothing runs again, the machine stays.
	m.sh(t, "sudo touch /opt/kept")
	m.must(t, cmdTimeout, "stop")
	out = m.start(t, buildTimeout)
	if hasWords(out, "run_layer") || hasWords(out, "run_user") {
		t.Errorf("second start ran the custom setup:\n%s", indent(out))
	}
	if n := runs(); n != 1 {
		t.Errorf("after a stop and start run_user ran %d times, want 1", n)
	}

	// run_user failing: a warning, the same machine, it runs again.
	write(customScript("one", "3"))
	out = m.start(t, buildTimeout)
	if !hasTag(out, "warning") || !hasWords(out, "run_user", "vmchamp logs --custom") {
		t.Errorf("failing run_user: no warning in\n%s", indent(out))
	}
	if got := m.sh(t, "test -e /opt/kept && echo kept || echo gone"); !strings.Contains(got, "kept") {
		t.Errorf("a changed run_user made a new machine")
	}
	if st := m.must(t, cmdTimeout, "status"); !hasWords(st, "run_user", "failed") {
		t.Errorf("status after the failure:\n%s", indent(st))
	}
	m.start(t, buildTimeout)
	if n := runs(); n != 3 {
		t.Errorf("run_user ran %d times, want 3 (changed, failed, again)", n)
	}
	write(customScript("one", "0"))
	m.start(t, buildTimeout)
	if n := runs(); n != 4 {
		t.Errorf("run_user ran %d times, want 4", n)
	}

	// run_layer changed: outdated, the running machine kept; stop and
	// --recreate.
	write(customScript("two", "0"))
	out = m.start(t, buildTimeout)
	if st := m.statusJSON(t); !hasTag(out, "warning") || len(st.Outdated) == 0 || !strings.Contains(strings.Join(st.Outdated, " "), "run_layer") {
		t.Errorf("changed run_layer: no warning, or unattended status not outdated by run_layer (%q):\n%s", st.Outdated, indent(out))
	}
	if got := m.sh(t, "cat /etc/custom-layer"); !strings.Contains(got, "mark=one") {
		t.Errorf("kept machine has\n%s", indent(got))
	}
	m.must(t, cmdTimeout, "stop")
	out = m.must(t, buildTimeout, "start", "--detach", "--recreate")
	m.wantRunning(t, "start --recreate", out)
	if got := m.sh(t, "cat /etc/custom-layer; test -e /opt/kept && echo kept || echo gone"); !strings.Contains(got, "mark=two") || !strings.Contains(got, "gone") {
		t.Errorf("recreated machine has\n%s", indent(got))
	}
	// The home stays (the host's), run_user runs on the new machine.
	if n := runs(); n != 5 {
		t.Errorf("run_user ran %d times, want 5 (the new machine)", n)
	}

	// run_layer writing into /root: the build fails, saying so.
	m.must(t, cmdTimeout, "stop")
	write(strings.Replace(customScript("three", "0"), "apt-get update >/dev/null\n\tapt-get install -y tree >/dev/null", "touch /root/x", 1))
	out, err := m.run(t, buildTimeout, "start", "--detach", "--recreate")
	if err == nil || !hasTag(out, "error") || !hasWords(out, "run_layer", "/root") {
		t.Errorf("run_layer writing /root: err %v\n%s", err, indent(out))
	}

	rmAndCheck(t, m)
	if _, err := os.Stat(file); err == nil {
		t.Errorf("rm left %s", file)
	}
}
