//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestNoTun: without a usable /dev/net/tun (faked in vmchamp's own mount
// namespace) start refuses before any build with the fix, and status
// reports it. Not writable only matters for rootless Podman: a rootful
// engine opens the device itself.
func TestNoTun(t *testing.T) {
	if out, err := exec.Command("unshare", "-r", "-m", "sh", "-c", "unshare -U --map-user=1000 --map-group=1000 true").CombinedOutput(); err != nil {
		t.Skipf("no unprivileged user and mount namespaces (unshare): %v %s", err, out)
	}
	fake := filepath.Join(live.root, "tun-file")
	if err := os.WriteFile(fake, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	// A root char device the user may not write (0644 on most hosts).
	const notRW = "/dev/kmsg"
	for _, b := range []string{"docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			out, _ := engineCmd(b, 20*time.Second, "info", "--format", "{{json .SecurityOptions}}")
			rootless := strings.Contains(out, "name=rootless")
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "notun"})
			t0 := time.Now()
			out, err := runNoTun(t, m, fake, "start", "--detach")
			t.Logf("%s: start without a tun device refused in %v", b, time.Since(t0).Round(time.Millisecond))
			// Wording: internal/engine's and internal/check's tests.
			wantRefused(t, "start without a tun device", out, err, "/dev/net/tun", "modprobe tun")
			if st := m.statusJSON(t); st.State != "none" {
				t.Errorf("start without a tun device went on: the machine is %q", st.State)
			}
			out = statusNoTun(t, m, fake)
			if !hasTag(out, "error") || !hasWords(out, "/dev/net/tun", "modprobe tun") {
				t.Errorf("status without a tun device:\n%s", indent(out))
			}
			if fi, err := os.Stat(notRW); err != nil || fi.Mode()&os.ModeCharDevice == 0 || fi.Mode().Perm()&0o002 != 0 {
				t.Logf("%s is no character device the user may not write: the case of a tun device not writable is left out", notRW)
				return
			}
			out, err = runNoTun(t, m, notRW, "start", "--detach")
			if rootless {
				// Refused with the other fix (chmod, not modprobe).
				wantRefused(t, "start on rootless Podman with a tun device not writable", out, err, "/dev/net/tun", "chmod 0666 /dev/net/tun")
				if st := m.statusJSON(t); st.State != "none" {
					t.Errorf("start on rootless Podman with a tun device not writable went on: the machine is %q", st.State)
				}
				out = statusNoTun(t, m, notRW)
				if !hasTag(out, "error") || !hasWords(out, "/dev/net/tun", "chmod 0666 /dev/net/tun") {
					t.Errorf("status on rootless Podman with a tun device not writable:\n%s", indent(out))
				}
				return
			}
			// Rootful: only status (start would build).
			out = statusNoTun(t, m, notRW)
			if strings.Contains(out, "/dev/net/tun") {
				t.Errorf("status on a rootful engine with a tun device not writable for the user:\n%s", indent(out))
			}
		})
	}
}

// statusNoTun is status by runNoTun, asked again while it says that the
// engine did not answer in time (its line "engine checks"): on a busy host it
// then knows nothing of the tun device.
func statusNoTun(t *testing.T, m *machine, src string) string {
	t.Helper()
	var out string
	for range 5 {
		if out, _ = runNoTun(t, m, src, "status"); !strings.Contains(out, "engine checks") {
			break
		}
		time.Sleep(10 * time.Second)
	}
	return out
}

// runNoTun runs vmchamp args with src mounted over /dev/net/tun, as the user
// again (a nested user namespace maps the mounting root back to the user).
func runNoTun(t *testing.T, m *machine, src string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	uid, gid := strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
	cmd := exec.CommandContext(ctx, "unshare", append([]string{"-r", "-m", "sh", "-c",
		`mount --bind "$0" /dev/net/tun && exec unshare -U --map-user=` + uid + ` --map-group=` + gid + ` "$@"`, src, live.bin}, args...)...)
	cmd.Dir = m.dir
	cmd.Env = m.env
	cmd.WaitDelay = 10 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := clean(out.String())
	m.record("$ (no usable tun: " + src + ") vmchamp " + strings.Join(args, " ") + "\n" + text)
	return text, err
}
