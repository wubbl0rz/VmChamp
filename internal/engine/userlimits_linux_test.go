package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// LC-2: a machine on rootless Podman gets half of each of the host's
// per-user limits (/proc/sys/user/max_*), so that the host user keeps
// the other half (editors' inotify instances, watches).
func TestUserLimitsOf(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{
		"max_inotify_instances": "128\n", "max_inotify_watches": "157822\n", "max_user_namespaces": "79951\n",
		"max_fanotify_groups": "128\n", "max_bad": "x\n", "other": "5\n", "max_neg": "-1\n",
	} {
		writeTestFile(t, filepath.Join(dir, name), v)
	}
	want := []string{"max_fanotify_groups=64", "max_inotify_instances=64", "max_inotify_watches=78911", "max_user_namespaces=39975"}
	if got := userLimitsOf(dir); !slices.Equal(got, want) {
		t.Errorf("userLimitsOf: %q, want %q", got, want)
	}
	if got := userLimitsOf(filepath.Join(dir, "none")); got != nil {
		t.Errorf("no dir: %q", got)
	}
	// This host's: every one half of what /proc/sys/user says.
	for _, kv := range hostUserLimits() {
		if !strings.HasPrefix(kv, "max_") || !strings.Contains(kv, "=") {
			t.Errorf("host limit %q", kv)
		}
	}
	for name, ok := range map[string]bool{"max_inotify_instances": true, "max_": false, "max_../x": false, "inotify": false, "max_A": false} {
		if userLimitName(name) != ok {
			t.Errorf("userLimitName(%q) = %v", name, !ok)
		}
	}
}

// container-limits refuses to run in the host's own user namespace
// (there it would lower the host's limits) and arguments that are no
// limit.
func TestContainerLimitsRefuses(t *testing.T) {
	if !isInitialUIDMap("         0          0 4294967295\n") || isInitialUIDMap("0 1000 1\n1 100000 65536\n") {
		t.Error("isInitialUIDMap")
	}
	b, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		t.Skip(err)
	}
	if !isInitialUIDMap(string(b)) {
		t.Skip("the test runs in a user namespace")
	}
	if err := ContainerLimits([]string{"max_inotify_instances=1"}); err == nil || !strings.Contains(err.Error(), "host's user namespace") {
		t.Errorf("in the host's user namespace: %v", err)
	}
}

// A rootless Podman machine on this host lowers its limits at each
// start; none on Docker or a rootful Podman (there the machine user is
// in the host's user namespace).
func TestBootOfUserLimits(t *testing.T) {
	if !localEngine() {
		t.Skip("no local engine endpoint")
	}
	if b := bootOf(false, engineKind{podman: true, rootless: true}, nil); !slices.Equal(b.userLimits, hostUserLimits()) {
		t.Errorf("rootless podman: %q", b.userLimits)
	}
	for _, k := range []engineKind{{}, {podman: true}} {
		if b := bootOf(true, k, nil); b.userLimits != nil {
			t.Errorf("%+v: %q", k, b.userLimits)
		}
	}
}
