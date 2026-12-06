//go:build builderlive

// Live test of the builder bootstrap: EnsureBuilderImage for real (pull,
// kernel download, the bootstrap VM), then one boot of the result with a
// data disk, checked over ssh. Needs /dev/kvm, qemu and network; the
// test binary is the bootstrap's /init, so it must be static:
//
//	CGO_ENABLED=0 go test -tags builderlive -count=1 -v -timeout 40m -run BuilderLive ./internal/engine/
//
// The builder stays in the cache.
package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestMain: as the bootstrap's /init, this binary is PID 1.
func TestMain(m *testing.M) {
	if IsInit() {
		Init()
	}
	os.Exit(m.Run())
}

func TestBuilderLive(t *testing.T) {
	ctx := context.Background()
	t0 := time.Now()
	img, err := EnsureBuilderImage(ctx, testLog{t})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("EnsureBuilderImage: %+v in %v", img, time.Since(t0).Round(time.Second))
	for _, p := range []string{img.Root, img.Kernel, img.Initrd} {
		out, _ := exec.Command("du", "-h", "--apparent-size", p).Output()
		used, _ := exec.Command("du", "-h", p).Output()
		t.Logf("%s apparent, %s used", strings.Fields(string(out))[0], strings.TrimSpace(string(used)))
	}
	t0 = time.Now()
	if again, err := EnsureBuilderImage(ctx, testLog{t}); err != nil || again != img {
		t.Fatalf("again: %+v %v", again, err)
	}
	t.Logf("cached: %v", time.Since(t0))

	// One boot of a copy, with a data disk.
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root.raw")
	if out, err := exec.Command("cp", "--sparse=always", img.Root, root).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	data := filepath.Join(tmp, "data.raw")
	if err := sparseFile(data, 8<<30); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(tmp, "id")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(key, pem.EncodeToMemory(blk), 0o600)
	sp, _ := ssh.NewPublicKey(pub)

	const name = "wp3-builderlive"
	dir, err := vmRuntimeDir(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vmCleanup(dir) })
	gnet := guestNetwork(netd.Network{})
	n, err := netd.New(netd.Config{Policy: egress.Internet(), Network: gnet, Log: func(s string) { t.Log("netd: " + s) }})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	sshSock := filepath.Join(dir, "ssh.sock")
	if err := n.AddForward(netd.Forward{Local: sshSock, Guest: netip.AddrPortFrom(gnet.Guest(), 22)}); err != nil {
		t.Fatal(err)
	}
	netSock := filepath.Join(dir, "net.sock")
	nctx, stop := context.WithCancel(ctx)
	defer stop()
	go n.ListenAndServe(nctx, netSock)
	if err := waitFor(ctx, 5*time.Second, nil, func() bool { return isSocket(netSock) }); err != nil {
		t.Fatal(err)
	}
	cmdline, err := KernelCmdline("root=/dev/vda rw console=ttyS0 net.ifnames=0", map[string]string{
		plan.CmdlineKey:  base64.StdEncoding.EncodeToString(ssh.MarshalAuthorizedKey(sp)),
		plan.CmdlineHost: "vmchamp-builder",
	})
	if err != nil {
		t.Fatal(err)
	}
	console := filepath.Join(tmp, "console.log")
	t0 = time.Now()
	if _, err := vmStart(ctx, VMSpec{
		Name: name, CPUs: 2, MemMiB: 2048,
		Kernel: img.Kernel, Initrd: img.Initrd, Cmdline: cmdline,
		Disks:     []VMDisk{{Path: root, Serial: "vmchamp-root"}, {Path: data, Serial: builderDataSerial}},
		NetSocket: netSock, RuntimeDir: dir, ConsoleLog: console,
	}); err != nil {
		t.Fatal(err)
	}
	target := &SSHTarget{
		AnyHostKey: true,
		Dial:       func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "unix", sshSock) },
		User:       builderUser,
		KeyFile:    key,
	}
	defer target.Close()
	if err := SSHWaitLogin(ctx, target, 3*time.Minute); err != nil {
		b, _ := os.ReadFile(console)
		t.Fatalf("%v; console:\n%s", err, b)
	}
	t.Logf("ssh login after %v", time.Since(t0).Round(100*time.Millisecond))
	run := func(user bool, stdin []byte, cmd string) (string, error) {
		var out bytes.Buffer
		o := SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", cmd}, Stdout: &out, Stderr: &out}, NoSudo: user}
		if stdin != nil {
			o.Stdin = bytes.NewReader(stdin)
		}
		err := SSHRun(ctx, target, o)
		return strings.TrimSpace(out.String()), err
	}
	out, err := run(true, nil, "systemctl is-system-running --wait")
	t.Logf("is-system-running: %s (%v after start)", out, time.Since(t0).Round(100*time.Millisecond))
	if out != "running" {
		failed, _ := run(true, nil, "systemctl --failed --no-legend; journalctl -b -p warning --no-pager | tail -30")
		t.Errorf("not running: %v\n%s", err, failed)
	}
	out, err = run(true, nil, "docker info --format '{{.ServerVersion}} {{.Driver}} {{.DockerRootDir}}'")
	t.Logf("docker info (as %s): %s", builderUser, out)
	if err != nil || !strings.Contains(out, builderDataDir+"/docker") {
		t.Errorf("docker info: %v", err)
	}
	out, _ = run(true, nil, "id; uname -r; hostname; findmnt -n -o SOURCE,FSTYPE / "+builderDataDir+"; df -h / "+builderDataDir+" | tail -2; ls /etc/ssh/ssh_host_*; cat /etc/resolv.conf | grep -v '^#'; getent hosts deb.debian.org")
	t.Logf("guest:\n%s", out)

	// vmchamp-mkdisk on a fake rootfs, as WP7 runs it (as root).
	dirE := func(n string) tarEntry { return tarEntry{h: tar.Header{Name: n, Typeflag: tar.TypeDir, Mode: 0o755}} }
	regE := func(n, data string) tarEntry {
		return tarEntry{h: tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644}, data: data}
	}
	rootfs := makeTar(t, []tarEntry{
		dirE("etc/"), regE("etc/hostname", "abc123\n"), regE(".dockerenv", ""),
		dirE("boot/vmchamp/"), regE("boot/vmchamp/vmlinuz", "K"), regE("boot/vmchamp/initrd", "I"),
		dirE("usr/bin/"), regE("usr/bin/hello", "hello"),
	})
	t1 := time.Now()
	out, err = run(false, rootfs, mkdiskPath+" 256M '-O ^orphan_file,^metadata_csum_seed' /tmp/mk 1 && ls -ls /tmp/mk && debugfs -R 'ls -l /etc' /tmp/mk/root.raw 2>/dev/null && e2fsck -fn /tmp/mk/root.raw")
	t.Logf("vmchamp-mkdisk in %v:\n%s", time.Since(t1).Round(100*time.Millisecond), out)
	if err != nil || !strings.Contains(out, "resolv.conf") || strings.Contains(out, "hostname") {
		t.Errorf("mkdisk: %v", err)
	}

	t1 = time.Now()
	if err := vmStop(ctx, dir, time.Minute); err != nil {
		t.Fatal(err)
	}
	t.Logf("vmStop in %v", time.Since(t1).Round(100*time.Millisecond))
}
