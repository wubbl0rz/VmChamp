//go:build vmlive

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

// TestNoTun: a host without a usable /dev/net/tun, for vmchamp only (a
// mount namespace of its own, where a regular file, or a character
// device not writable for the user, lies over /dev/net/tun): on each
// container engine of VMCHAMP_LIVE_BACKENDS start refuses at once,
// before any build, with the fix, and status reports the error. Not
// writable is no problem for a rootful engine (it opens the device
// itself), only for rootless Podman. No machine is made.
func TestNoTun(t *testing.T) {
	if out, err := exec.Command("unshare", "-r", "-m", "sh", "-c", "unshare -U --map-user=1000 --map-group=1000 true").CombinedOutput(); err != nil {
		t.Skipf("no unprivileged user and mount namespaces (unshare): %v %s", err, out)
	}
	fake := filepath.Join(live.root, "tun-file")
	if err := os.WriteFile(fake, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	// A character device of root's the user may not write (the kernel's
	// log: 0644 on most hosts).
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
			// Refused naming the device and the fix (the words:
			// internal/engine's and internal/check's tests), before
			// anything: no machine made.
			wantRefused(t, "start without a tun device", out, err, "/dev/net/tun", "modprobe tun")
			if st := m.statusJSON(t); st.State != "none" {
				t.Errorf("start without a tun device went on: the machine is %q", st.State)
			}
			// status: an error of the item /dev/net/tun, with the fix.
			out, _ = runNoTun(t, m, fake, "status")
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
				out, _ = runNoTun(t, m, notRW, "status")
				if !hasTag(out, "error") || !hasWords(out, "/dev/net/tun", "chmod 0666 /dev/net/tun") {
					t.Errorf("status on rootless Podman with a tun device not writable:\n%s", indent(out))
				}
				return
			}
			// A rootful engine: only status (start would build).
			out, _ = runNoTun(t, m, notRW, "status")
			if strings.Contains(out, "/dev/net/tun") {
				t.Errorf("status on a rootful engine with a tun device not writable for the user:\n%s", indent(out))
			}
		})
	}
}

// runNoTun runs vmchamp args for m in a mount namespace where src lies
// over /dev/net/tun, as the user again (a nested user namespace maps
// the outer one's root, who mounts, back to the user's uid and gid).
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
