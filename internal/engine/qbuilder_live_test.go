//go:build qbuilderlive

// Live test of the QEMU builder and the vm base disks. The builder image
// is a copy of one EnsureBuilderImage made (QBLIVE_IMG, a dir with
// root.raw, vmlinuz and initrd, named by its rev), standing in for it so
// the test skips the bootstrap. Needs /dev/kvm, qemu and network:
//
//	QBLIVE_IMG=~/.cache/vmchamp/vm/builder/<rev> QBLIVE_DIR=/var/tmp/wp7 \
//	  go test -tags qbuilderlive -count=1 -v -timeout 60m -run QBuilderLive ./internal/engine/
package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// standinBuilderImage copies the image in src to dir once (each boot
// runs on an overlay on it) and returns it.
func standinBuilderImage(src, dir string) func(context.Context, io.Writer) (BuilderImage, error) {
	return func(ctx context.Context, log io.Writer) (BuilderImage, error) {
		img := BuilderImage{Root: filepath.Join(dir, "root.raw"), Kernel: filepath.Join(dir, "vmlinuz"), Initrd: filepath.Join(dir, "initrd"), Rev: filepath.Base(src)}
		if vmBaseFiles(dir).complete() {
			return img, nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return img, err
		}
		for _, f := range []string{"vmlinuz", "initrd", "root.raw"} {
			if err := copyDisk(filepath.Join(src, f), filepath.Join(dir, f)); err != nil {
				return img, err
			}
		}
		return img, nil
	}
}

func TestQBuilderLive(t *testing.T) {
	src := os.Getenv("QBLIVE_IMG")
	if src == "" {
		t.Skip("QBLIVE_IMG not set")
	}
	dir := os.Getenv("QBLIVE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("VMCHAMP_ENGINE", "vm")
	os.MkdirAll(filepath.Join(dir, "home"), 0o755)
	old, oldRev, oldNetd := ensureBuilderImage, qbuilderWantRev, helperExe
	ensureBuilderImage = standinBuilderImage(src, filepath.Join(dir, "builder-img"))
	qbuilderWantRev = func() string { return filepath.Base(src) }
	// The builder's netd and consoled are vmchamp's, detached: not this binary.
	exe := filepath.Join(dir, "vmchamp")
	if out, err := exec.Command("go", "build", "-o", exe, "../../cmd/vmchamp").CombinedOutput(); err != nil {
		t.Fatalf("go build vmchamp: %v\n%s", err, out)
	}
	helperExe = func() (string, error) { return exe, nil }
	defer func() { ensureBuilderImage, qbuilderWantRev, helperExe = old, oldRev, oldNetd }()
	ctx := context.Background()
	log := testLog{t}
	t.Cleanup(func() {
		if run, err := vmRuntimeDir(builderRunName(QBuilderName)); err == nil {
			vmCleanup(run)
		}
	})

	p := &project.Project{Name: "wp7", User: "max", UID: 1000, GID: 1000}
	d := plan.Debian
	df, hash := plan.BaseDockerfile(p, d, plan.Host{}, true)
	ref := plan.BaseImage(hash)
	build := func(e *VMEngine) time.Duration {
		t0 := time.Now()
		if err := Pull(ctx, e.Cli, d.From, nil, nil); err != nil {
			t.Fatal(err)
		}
		lf, _ := os.Create(filepath.Join(dir, "build.log"))
		defer lf.Close()
		if err := Build(ctx, e.Cli, BuildOptions{Dockerfile: df, Context: t.TempDir(), OutRef: ref, WorkingDir: plan.WorkDir, Log: lf, LogPath: lf.Name()}); err != nil {
			t.Fatal(err)
		}
		return time.Since(t0)
	}

	// 1: boot the builder, build, make the disk, stop.
	t0 := time.Now()
	e, err := ConnectVM(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ConnectVM (builder %s, via %s) in %v", e.Desc, e.Via, time.Since(t0).Round(time.Millisecond))
	if e.Via != ViaBuilder {
		t.Fatalf("via %s", e.Via)
	}
	t.Logf("build of %s (vm=true): %v", ref, build(e).Round(time.Second))
	img, err := Image(e.Cli, ref)
	if err != nil || img == nil {
		t.Fatal("no image", err)
	}
	t0 = time.Now()
	disk, err := e.MakeVMBase(ctx, ref, img.ID, MkdiskOptions{Ext4Opts: d.Ext4Opts(), Resolved: d.Resolved()})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("MakeVMBase: %s in %v", disk, time.Since(t0).Round(time.Millisecond))
	t0 = time.Now()
	e.Close()
	t.Logf("Close (builder powerdown) in %v", time.Since(t0).Round(time.Millisecond))
	if _, ok := qbuilderAlive(); ok {
		t.Fatal("builder still runs")
	}
	files, ok := VMBaseOf(Base{Disk: disk})
	if !ok {
		t.Fatal("disk not in the cache")
	}
	for _, f := range []string{files.Root, files.Kernel, files.Initrd} {
		fi, _ := os.Stat(f)
		t.Logf("  %s: %d MiB apparent", f, fi.Size()>>20)
	}
	t.Logf("  on disk: %s", sizeText(diskUsage(files.Dir)))

	// 2: the layer cache survives a builder restart.
	t0 = time.Now()
	e, err = ConnectVM(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ConnectVM again in %v", time.Since(t0).Round(time.Millisecond))
	// Build has no step cache (one container, one commit): what the data
	// disk keeps is the images, the FROM pull among them.
	kept, _ := Image(e.Cli, ref)
	from, _ := Image(e.Cli, d.From)
	if kept == nil || kept.ID != img.ID || from == nil {
		t.Fatalf("images lost across the restart: %v %v", kept, from)
	}
	t.Logf("after the restart: %s still %.19s, %s there", ref, kept.ID, d.From)
	t.Logf("rebuild (FROM pulled already): %v", build(e).Round(time.Millisecond))
	e.Close()

	// 3: boot the disk with netd and log in.
	m := filepath.Join(dir, "machine")
	t0 = time.Now()
	if err := CopyVMDisk(files, m, 16); err != nil {
		t.Fatal(err)
	}
	t.Logf("CopyVMDisk in %v, %s on disk", time.Since(t0).Round(time.Millisecond), sizeText(diskUsage(m)))
	run, err := vmRuntimeDir("wp7-machine")
	if err != nil {
		t.Fatal(err)
	}
	defer vmCleanup(run)
	if err := startNetd(ctx, run, qbuilderNetdArgs(run, dir, guestNetwork(netd.Network{}))); err != nil {
		t.Fatal(err)
	}
	key, pub, err := runcfg.EnsureKey(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	cmdline, err := KernelCmdline("root=/dev/vda rw console=ttyS0 quiet net.ifnames=0 systemd.ssh_auto=0", map[string]string{
		plan.CmdlineKey: base64.StdEncoding.EncodeToString([]byte(pub)), plan.CmdlineHost: "wp7-machine",
	})
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	if _, err := vmStart(ctx, VMSpec{
		Name: "wp7-machine", CPUs: 2, MemMiB: 2048,
		Kernel: filepath.Join(m, "vmlinuz"), Initrd: filepath.Join(m, "initrd"), Cmdline: cmdline,
		Disks:     []VMDisk{{Path: filepath.Join(m, "root.raw")}},
		NetSocket: filepath.Join(run, qbuilderNetSock), RuntimeDir: run, ConsoleLog: filepath.Join(dir, "machine-console.log"),
	}); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(run, qbuilderSSHSock)
	tg := &SSHTarget{User: "max", KeyFile: key, AnyHostKey: true, Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
	defer tg.Close()
	if err := SSHWaitLogin(ctx, tg, 3*time.Minute); err != nil {
		t.Fatalf("%v%s", err, logTail(filepath.Join(dir, "machine-console.log")))
	}
	t.Logf("ssh login %v after boot", time.Since(t0).Round(time.Millisecond))
	var out bytes.Buffer
	if err := SSHRun(ctx, tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c",
		"uname -r; hostname; systemd-detect-virt; findmnt -n -o SOURCE,FSTYPE,SIZE /; ls -l /etc/resolv.conf; test -e /.dockerenv && echo DOCKERENV; systemctl is-system-running; getent hosts deb.debian.org"},
		Stdout: &out, Stderr: &out}, NoSudo: true}); err != nil {
		t.Logf("guest:\n%s", out.String())
		t.Fatal(err)
	}
	t.Logf("guest:\n%s", out.String())
	if strings.Contains(out.String(), "DOCKERENV") || !strings.Contains(out.String(), "wp7-machine") {
		t.Error("guest checks failed")
	}
	t0 = time.Now()
	if err := vmStop(ctx, run, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	t.Logf("machine powerdown in %v", time.Since(t0).Round(time.Millisecond))

	bd, _ := qbuilderDir()
	t.Logf("cache: builder dir %s: %s on disk; bases %s", bd, sizeText(diskUsage(bd)), files.Dir)
}
