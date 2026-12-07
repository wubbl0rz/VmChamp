//go:build vmlive

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// builderTaintFile is the file TestBaseBuild (builder) writes into the
// builder's root during one build (security audit VM-F6: the next
// boot of the builder must not have it).
const builderTaintFile = "/etc/vmchamp-e2e-taint"

// builderRunDir is the builder's runtime dir (engine.vmRuntimePath).
func builderRunDir() string {
	sum := sha256.Sum256([]byte(engine.QBuilderName))
	return filepath.Join(live.run, "vmchamp", hex.EncodeToString(sum[:])[:12])
}

// builderRunning tells whether the builder's qemu runs.
func builderRunning() bool {
	b, err := os.ReadFile(filepath.Join(builderRunDir(), "qemu.pid"))
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pidAlive(pid)
}

// builderReady tells whether the builder finished its boot (its ready
// file) and runs.
func builderReady() bool {
	_, err := os.Stat(filepath.Join(builderRunDir(), "ready"))
	return err == nil && builderRunning()
}

// builderOverlay is the overlay the builder's qemu has open as its root
// ("" if none).
func builderOverlay(t *testing.T) string {
	b, _ := os.ReadFile(filepath.Join(builderRunDir(), "qemu.pid"))
	pid := strings.TrimSpace(string(b))
	fds, _ := os.ReadDir("/proc/" + pid + "/fd")
	for _, fd := range fds {
		p, err := os.Readlink("/proc/" + pid + "/fd/" + fd.Name())
		if err == nil && strings.HasPrefix(filepath.Base(p), "root-") && strings.HasSuffix(p, ".qcow2") {
			return p
		}
	}
	t.Logf("no overlay among qemu %s's files", pid)
	return ""
}

// builderRoot runs cmd as root in the builder, through its ssh socket
// with vmchamp's key in the run's HOME (as the builder's user, sudo).
func builderRoot(t *testing.T, cmd string) (string, error) {
	key, _, err := runcfg.EnsureKey(live.home)
	if err != nil {
		return "", err
	}
	sock := filepath.Join(builderRunDir(), "ssh.sock")
	tg := &engine.SSHTarget{User: "vmchamp", KeyFile: key, AnyHostKey: true, Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
	defer tg.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out engine.HeadBuffer
	err = engine.SSHRun(ctx, tg, engine.SSHRunOptions{ExecOptions: engine.ExecOptions{Command: []string{"sh", "-c", cmd}, Stdout: &out, Stderr: &out}})
	return out.String(), err
}

// TestGuestGuard: the in-machine commands of a vm refuse outside one.
// vmchamp internal reclaimd, guest settime and guest hostname run as root in a
// user and mount namespace where nothing says vmchamp vm (no
// /etc/vmchamp/machine, a host's kernel command line): each exits 1
// with the error, before it does anything (reclaimd prints no start
// line). Skipped without unprivileged user namespaces.
func TestGuestGuard(t *testing.T) {
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("no unshare")
	}
	if out, err := exec.Command("unshare", "-Urm", "true").CombinedOutput(); err != nil {
		t.Skipf("no unprivileged user namespaces: %v %s", err, out)
	}
	dir := t.TempDir()
	cmdline := filepath.Join(dir, "cmdline")
	if err := os.WriteFile(cmdline, []byte("BOOT_IMAGE=/vmlinuz root=UUID=1 ro quiet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	os.Mkdir(empty, 0o755)
	// On a host that is itself a vmchamp vm: its marks hidden.
	hide := "mount --bind " + empty + " /etc/vmchamp 2>/dev/null; mount --bind " + cmdline + " /proc/cmdline && "
	for _, args := range [][]string{{"internal", "reclaimd"}, {"internal", "guest", "settime", strconv.FormatInt(time.Now().UnixNano(), 10)}, {"internal", "guest", "hostname"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		c := exec.CommandContext(ctx, "unshare", append([]string{"-Urm", "sh", "-c", hide + `exec "$0" "$@"`, live.bin}, args...)...)
		out, err := c.CombinedOutput()
		timedOut := ctx.Err() != nil
		cancel()
		code := -1
		if c.ProcessState != nil {
			code = c.ProcessState.ExitCode()
		}
		text := string(out)
		t.Logf("as root, not in a vmchamp vm: vmchamp %s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(text))
		// Refused at once (exit 1, error:, naming where it runs; the
		// words: cmd/vmchamp/guestguard_test.go), not run: reclaimd
		// would run on (the timeout), settime and hostname exit 0.
		if code != 1 || !hasTag(text, "error") || !hasWords(text, "vmchamp vm") || timedOut {
			t.Errorf("vmchamp %s: exit %d (%v), want 1 with the error:\n%s", strings.Join(args, " "), code, err, text)
		}
	}
}
