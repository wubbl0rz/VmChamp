//go:build vmlive

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// builderTaint is the file TestBuilderFresh writes into the builder's
// root during one build.
const builderTaint = "/etc/vmchamp-e2e-taint"

// TestBuilderFresh (security audit VM-F6): each boot of the builder VM
// runs on a throwaway overlay of its own on the fixed image. Two starts
// one after the other, each building a base of its own (the first
// distro, with a timezone of the test's: a base nobody else has), each
// booting the builder: during the first, root in the builder writes a
// file into its root; the builder stops after it and its overlay is
// gone; during the second, on another overlay, the file is not there.
// The image's root.raw stays read-only and unchanged.
func TestBuilderFresh(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	d := cfg.distros[0]
	var bases []string
	t.Cleanup(func() {
		// Bases of this test's timezones only: no other machine is on
		// them, and the next run (also with a kept cache) builds again.
		for _, b := range bases {
			if b != "" {
				os.RemoveAll(filepath.Join(live.cache, "vmchamp", "vm", "bases", b))
			}
		}
	})
	var overlays []string
	for i, tz := range []string{"Etc/GMT+5", "Etc/GMT+7"} {
		m := newMachine(t, machineOpts{backend: "vm", distro: d, role: "bf" + strconv.Itoa(i+1), network: "internet"})
		type result struct {
			out string
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := m.runEnv(t, buildTimeout, []string{"TZ=" + tz}, "start")
			done <- result{out, err}
		}()
		cmd := "echo vmchamp-e2e > " + builderTaint + " && sync && echo written"
		if i > 0 {
			cmd = "if test -e " + builderTaint + "; then echo tainted; else echo clean; fi"
		}
		var said, overlay string
		var r result
		got := false
	wait:
		for {
			select {
			case r = <-done:
				got = true
				break wait
			case <-time.After(500 * time.Millisecond):
			}
			if said != "" || !builderReady() {
				continue
			}
			overlay = builderOverlay(t)
			out, err := builderRoot(t, cmd)
			if err != nil {
				t.Errorf("start %d: in the builder: %v\n%s", i+1, err, out)
				said = "-"
				continue
			}
			said = strings.TrimSpace(out)
			t.Logf("start %d (TZ=%s): the builder's root on %s: %s", i+1, tz, filepath.Base(overlay), said)
		}
		if !got || r.err != nil || !strings.Contains(r.out, m.name+"  ready in") {
			t.Fatalf("start %d: %v\n%s", i+1, r.err, indent(r.out))
		}
		bases = append(bases, baseOf(m))
		switch {
		case said == "":
			t.Fatalf("start %d: the builder never was ready while it ran (no build?):\n%s", i+1, indent(r.out))
		case i == 0 && said != "written":
			t.Fatalf("start 1: writing %s in the builder: %q", builderTaint, said)
		case i > 0 && said != "clean":
			t.Errorf("start %d: the builder's root has %s from the build before: %q", i+1, builderTaint, said)
		}
		if overlay == "" || slices.Contains(overlays, overlay) {
			t.Errorf("start %d: the builder's overlay %q (before: %q)", i+1, overlay, overlays)
		}
		overlays = append(overlays, overlay)
		// The start let go of the builder, the last user: it stopped,
		// and its overlay went with it.
		waitUntil(t, 90*time.Second, "the builder to stop and its overlay to go", func() (bool, string) {
			left, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "builder", "root-*.qcow2*"))
			return !builderRunning() && len(left) == 0, fmt.Sprintf("running %t, overlays %q", builderRunning(), left)
		})
		rmAndCheck(t, m)
	}
	// The image: read-only, as its bootstrap sealed it.
	roots, _ := filepath.Glob(filepath.Join(live.cache, "vmchamp", "vm", "builder", "*", "root.raw"))
	if len(roots) == 0 {
		t.Fatal("no builder image")
	}
	for _, r := range roots {
		fi, err := os.Stat(r)
		if err != nil || fi.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s: %v %v, want read-only", r, fi.Mode(), err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(r), "root.sum")); err != nil {
			t.Errorf("%s: no sum: %v", r, err)
		}
	}
}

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
		if code != 1 || !strings.Contains(text, "runs only in a vmchamp vm") || strings.Contains(text, "reclaimd: every") || timedOut {
			t.Errorf("vmchamp %s: exit %d (%v), want 1 with the error:\n%s", strings.Join(args, " "), code, err, text)
		}
	}
}
