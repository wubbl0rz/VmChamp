package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	docker "github.com/fsouza/go-dockerclient"
	"github.com/sirupsen/logrus"

	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The vm backend's builder: a VM running dockerd, shared by concurrent
// builds and stopped by the last user (lockShared). vda is a throwaway qcow2
// overlay on the builder image (builderroot.go), vdb the persistent layer
// cache; its netd outlives the starting run so others can use it. Each run
// reaches dockerd via its own docker.sock in $XDG_RUNTIME_DIR/vmchamp/builder.

// QBuilderName is the builder VM's name: vmchamp's own (project.Reserved).
const QBuilderName = project.BuilderName

// qbuilderHost is the builder's hostname.
const qbuilderHost = "vmchamp-builder"

// The builder's sizes; see qbuilderCPUs and qbuilderMem.
const (
	qbuilderDataGiB   = 64
	qbuilderCPUsMax   = 8
	qbuilderMemMinMiB = 2048
	qbuilderMemMaxMiB = 4096
)

// qbuilderDocker is dockerd's socket in the builder.
const qbuilderDocker = "/run/docker.sock"

// Files of the builder's runtime dir.
const (
	qbuilderNetSock = "net.sock"
	qbuilderSSHSock = "ssh.sock"
	qbuilderRevFile = "rev"
	// qbuilderReady holds "<qemu pid> <rev>" once dockerd answers; without it
	// the starter died mid-boot.
	qbuilderReady = "ready"
)

// ensureBuilderImage is a var for tests.
var ensureBuilderImage = EnsureBuilderImage

// qbuilderWantRev is a var for tests: their stand-in image has another rev.
var qbuilderWantRev = BuilderRev

// QBuilder is a run's use of the builder VM (StartQBuilder).
type QBuilder struct {
	ssh  *SSHTarget
	cli  *docker.Client
	sock string // this run's docker.sock
	run  string // the builder's runtime dir
	log  io.Writer

	hold       *sharedHold
	releaseRev func() // useBuilderRev's
	stopServe  func()
	once       sync.Once
	ConsoleLog string
}

// SSH is the builder's ssh, as builderUser.
func (b *QBuilder) SSH() *SSHTarget { return b.ssh }

// Client is the builder's dockerd.
func (b *QBuilder) Client() *docker.Client { return b.cli }

// Socket is this run's docker.sock for the builder.
func (b *QBuilder) Socket() string { return b.sock }

// qbuilderDir is <cache>/vmchamp/vm/vmchamp-builder: the data disk, the logs.
func qbuilderDir() (string, error) {
	_, dir, err := builderDir()
	return dir, err
}

// The builder's logs. The console log holds the last boot only (rotated at
// consoleMax to console.log.1); netd's is appended across boots, as it logs little.
const (
	qbuilderConsoleFile = "console.log"
	qbuilderNetdLog     = "netd.log"
	BuilderLogCommand   = "vmchamp logs --builder"
)

// BuilderConsoleLog is the path of the builder's console log (vmchamp logs --builder).
func BuilderConsoleLog() (string, error) {
	dir, err := qbuilderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, qbuilderConsoleFile), nil
}

// BuilderNetLog is the path of the builder's netd log (vmchamp logs --builder).
func BuilderNetLog() (string, error) {
	dir, err := qbuilderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, qbuilderNetdLog), nil
}

// qbuilderLock is EngineQBuilder's lock file and its users dir (sharedUsers).
func qbuilderLock() (path, users string, err error) {
	dir, err := lockDir()
	if err != nil {
		return "", "", err
	}
	return enginePath(dir, EngineQBuilder), filepath.Join(dir, "qbuilder-users"), nil
}

// sockSeq tells this process's docker sockets apart.
var sockSeq atomic.Int64

// qbuilderSocket is a new per-run docker.sock in the 0700 vmchamp runtime dir.
func qbuilderSocket() (string, error) {
	run, err := vmRuntimeDir(builderRunName(QBuilderName))
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(run), "builder", fmt.Sprintf("docker-%d-%d.sock", os.Getpid(), sockSeq.Add(1))), nil
}

// qbuilderCPUs caps at 8: concurrent builds are mostly single-threaded
// (a package manager, an mkfs, a tar).
func qbuilderCPUs() int { return min(qbuilderCPUsMax, runtime.NumCPU()) }

// hostMemMiB is MemTotal, 0 if unknown; a var for tests.
var hostMemMiB = func() int { return int(runcfg.HostMemory() >> 20) }

// qbuilderMem is a quarter of the host's memory, clamped to 2-4 GiB: a build
// peaks at about 1 GiB, so three fit in 4 GiB. QEMU's memfd fills only as
// touched and is freed at stop, and a quarter leaves room for machines.
func qbuilderMem() int {
	return max(qbuilderMemMinMiB, min(qbuilderMemMaxMiB, hostMemMiB()/4))
}

// qbuilderSpec boots img with root (a throwaway overlay, newBuilderOverlay)
// and the data disk; pub goes on the kernel command line.
func qbuilderSpec(img BuilderImage, root, pub, data, runDir, console string) (VMSpec, error) {
	cmdline, err := KernelCmdline(vmCmdlineBase, map[string]string{
		plan.CmdlineKey:  base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(pub))),
		plan.CmdlineHost: qbuilderHost,
	})
	if err != nil {
		return VMSpec{}, err
	}
	return VMSpec{
		Name: QBuilderName, CPUs: qbuilderCPUs(), MemMiB: qbuilderMem(),
		Kernel: img.Kernel, Initrd: img.Initrd, Cmdline: cmdline,
		Disks: []VMDisk{
			// Thrown away after the boot, so flushes may be ignored.
			{Path: root, Format: FormatQcow2, Serial: vmRootSerial, NoFlush: true},
			{Path: data, Serial: builderDataSerial},
		},
		NetSocket:  filepath.Join(runDir, qbuilderNetSock),
		RuntimeDir: runDir,
		ConsoleLog: console,
		ConsoleCap: true, // a Dockerfile runs as root in it
	}, nil
}

// qbuilderNetdArgs: internet mode, ssh.sock forwarded to sshd, log in dir.
func qbuilderNetdArgs(runDir, dir string, w netd.Network) []string {
	return []string{"internal", "netd",
		"--socket", filepath.Join(runDir, qbuilderNetSock),
		"--network", w.String(),
		"--mode", "internet",
		"--forward", netd.Forward{Local: filepath.Join(runDir, qbuilderSSHSock), Guest: netip.AddrPortFrom(w.Guest(), 22)}.String(),
		"--log", filepath.Join(dir, qbuilderNetdLog),
	}
}

// ensureData makes the sparse data disk if there is none.
func ensureData(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = f.Truncate(qbuilderDataGiB << 30)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// qbuilderAlive returns a running builder's rev; it creates no dir.
func qbuilderAlive() (rev string, running bool) {
	_, run := vmRuntimePath(builderRunName(QBuilderName))
	if _, ok := vmAlive(run); !ok {
		return "", false
	}
	b, _ := os.ReadFile(filepath.Join(run, qbuilderRevFile))
	return strings.TrimSpace(string(b)), true
}

// qbuilderUsable: qemu and netd run, the ready file names this qemu, rev is want.
func qbuilderUsable(runDir, want string) bool {
	pid, ok := vmAlive(runDir)
	if !ok {
		return false
	}
	if _, ok := helperPid(filepath.Join(runDir, vmNetdPid)); !ok {
		return false
	}
	b, err := os.ReadFile(filepath.Join(runDir, qbuilderReady))
	return err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(pid)+" "+want
}

// StartQBuilder uses the running builder or boots one (building its image if
// needed) when none runs, it is half started or of another rev; it returns
// once dockerd answers. Stop releases it; the last user stops the VM.
func StartQBuilder(ctx context.Context, log io.Writer) (*QBuilder, error) {
	run, err := vmRuntimeDir(builderRunName(QBuilderName))
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	key, pub, err := runcfg.EnsureKey(home)
	if err != nil {
		return nil, err
	}
	dir, err := qbuilderDir()
	if err != nil {
		return nil, err
	}
	sock, err := qbuilderSocket()
	if err != nil {
		return nil, err
	}
	lock, users, err := qbuilderLock()
	if err != nil {
		return nil, err
	}
	b := &QBuilder{run: run, sock: sock, log: log, ConsoleLog: filepath.Join(dir, qbuilderConsoleFile)}
	// Keep this rev's image while we may boot or use it, also while waiting out another rev.
	if b.releaseRev, err = useBuilderRev(dir, qbuilderWantRev()); err != nil {
		return nil, err
	}
	b.ssh = qbuilderSSH(run, key)
	ok := false
	defer func() {
		if !ok {
			b.Stop()
		}
	}()
	owner := ""
	if o := lockOwner.Load(); o != nil {
		owner = *o
	}
	b.hold, err = lockShared(ctx, lock, sharedOpts{
		usable:  func() bool { return qbuilderUsable(run, qbuilderWantRev()) },
		prepare: func(ctx context.Context) error { return bootQBuilder(ctx, log, run, dir, pub, b.ssh) },
		action:  "starting " + QBuilderName,
		waiting: func(ahead int) {
			ui.Sub(log, "%s, waiting%s", qbuilderBusy(lock), AheadText(ahead))
		},
		users: users, owner: owner,
	})
	if err != nil {
		return nil, err
	}
	if err := b.serveDocker(ctx, qbuilderDocker); err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}

// qbuilderSSH is the sshd of the builder in run, behind its netd.
func qbuilderSSH(run, key string) *SSHTarget {
	sock := filepath.Join(run, qbuilderSSHSock)
	return &SSHTarget{User: builderUser, KeyFile: key, AnyHostKey: true, Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
}

// stopQBuilder is vmStop for the builder, whose kernel may not know the
// power button (guestArch.builderPoweroff): it is told over ssh, and one that
// cannot be told ends at once.
func stopQBuilder(ctx context.Context, run string, timeout time.Duration) error {
	if _, ok := vmAlive(run); ok && hostGuest.builderPoweroff && !qbuilderPoweroff(ctx, run) {
		timeout = 0
	}
	return vmStop(ctx, run, timeout)
}

// qbuilderPoweroff has the builder in run power itself off, false if it does
// not take the command.
func qbuilderPoweroff(ctx context.Context, run string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	key, _, err := runcfg.EnsureKey(home)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	t := qbuilderSSH(run, key)
	defer t.Close()
	err = SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"systemctl", "poweroff", "--no-block"}}})
	// It may take the session down before its answer.
	se, ok := errors.AsType[*SSHError](err)
	return err == nil || ok && se.Stage == "session"
}

// bootQBuilder runs with EngineQBuilder's lock held exclusively: it stops
// whatever runs (another rev, a half-started boot), boots, waits for ssh and
// dockerd, and writes the ready file last. On error it stops what it started.
func bootQBuilder(ctx context.Context, log io.Writer, run, dir, pub string, t *SSHTarget) error {
	// Stop first: a new image may replace the disk it runs on.
	if rev, ok := qbuilderAlive(); ok {
		ui.Sub(log, "stopping %s (rev %s): not usable as it is", QBuilderName, rev)
		if err := stopQBuilder(ctx, run, 30*time.Second); err != nil {
			return err
		}
	}
	vmCleanup(run) // a netd left over
	// Safe: EngineQBuilder's lock is ours, so no builder uses them.
	if err := dropBuilderOverlays(dir); err != nil {
		return err
	}
	run, err := vmRuntimeDir(builderRunName(QBuilderName))
	if err != nil {
		return err
	}
	img, err := ensureBuilderImage(ctx, log)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data := filepath.Join(dir, "data.raw")
	if err := ensureData(data); err != nil {
		return err
	}
	t0 := time.Now()
	ok := false
	defer func() {
		if !ok {
			stopQBuilder(context.Background(), run, 30*time.Second)
			dropBuilderOverlays(dir)
		}
	}()
	root, err := newBuilderOverlay(dir, img)
	if err != nil {
		return err
	}
	spec, err := qbuilderSpec(img, root, pub, data, run, filepath.Join(dir, qbuilderConsoleFile))
	if err != nil {
		return err
	}
	if err := startNetd(ctx, run, qbuilderNetdArgs(run, dir, guestNetwork(netd.Network{}))); err != nil {
		return fmt.Errorf("%s: netd: %w", QBuilderName, err)
	}
	pid, err := vmStart(ctx, spec)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(run, qbuilderRevFile), []byte(img.Rev+"\n"), 0o600); err != nil {
		return err
	}
	if err := waitLogin(ctx, QBuilderName, pid, t, 3*time.Minute, run, spec.ConsoleLog); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("%w\nthe whole log: %s", err, BuilderLogCommand)
	}
	// Wait for dockerd before other runs are let in.
	var out HeadBuffer
	if err := SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{
		Command: []string{"sh", "-c", "timeout 60 sh -c 'until docker info >/dev/null 2>&1; do sleep 0.2; done'"},
		Stdout:  &out, Stderr: &out,
	}, NoSudo: true}); err != nil {
		return fmt.Errorf("dockerd in %s does not answer: %w%s\nthe whole log: %s", QBuilderName, err, logTail(spec.ConsoleLog), BuilderLogCommand)
	}
	if err := os.WriteFile(filepath.Join(run, qbuilderReady), []byte(strconv.Itoa(pid)+" "+img.Rev+"\n"), 0o600); err != nil {
		return err
	}
	ui.Sub(log, "%s started in %s (%d CPUs, %s)", QBuilderName, ui.Dur(time.Since(t0)), spec.CPUs, ui.Bytes(int64(spec.MemMiB)<<20))
	ok = true
	return nil
}

// qbuilderBusy says who holds the builder's lock: a run starting/stopping it, or those building.
func qbuilderBusy(path string) string {
	_, users, err := qbuilderLock()
	if err != nil {
		users = ""
	}
	return qbuilderBusyIn(path, users)
}

// qbuilderBusyIn is qbuilderBusy with the users dir given.
func qbuilderBusyIn(path, dir string) string {
	if h := HolderText(path); h != "" {
		if a := holderAction(path); a != "" {
			return "another vmchamp" + h + " is " + a
		}
		return "another vmchamp" + h + " is using the VM " + QBuilderName
	}
	var us []sharedUser
	if dir != "" {
		us = sharedUsers(dir)
	}
	var who []string
	for _, u := range us {
		if u.Owner != "" {
			who = append(who, u.Owner+", pid "+strconv.Itoa(u.PID))
		} else {
			who = append(who, "pid "+strconv.Itoa(u.PID))
		}
	}
	switch len(who) {
	case 0:
		return "another vmchamp is using the VM " + QBuilderName
	case 1:
		return "another vmchamp (" + who[0] + ") is building in the VM " + QBuilderName
	}
	return strconv.Itoa(len(who)) + " other vmchamp runs (" + strings.Join(who, "; ") + ") are building in the VM " + QBuilderName
}

// serveDocker forwards the builder's dockerd at remote to b.sock and waits until it answers.
func (b *QBuilder) serveDocker(ctx context.Context, remote string) error {
	stop, err := ServeSSHUnix(context.Background(), b.ssh, remote, b.sock)
	if err != nil {
		return err
	}
	b.stopServe = stop
	if b.cli, err = docker.NewClient("unix://" + b.sock); err != nil {
		return err
	}
	if err := pingDocker(ctx, b.cli, 60*time.Second); err != nil {
		return fmt.Errorf("dockerd in %s does not answer: %w", QBuilderName, err)
	}
	return nil
}

// logrusTo sends gvisor-tap-vsock's logrus to w at warn level: it reports
// every disconnect, which must not reach the terminal.
func logrusTo(w io.Writer) {
	logrus.SetLevel(logrus.WarnLevel)
	logrus.SetOutput(w)
}

// netLog drops writes after Close, since logrus may still write.
type netLog struct {
	mu sync.Mutex
	f  *os.File
}

func (l *netLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Write(b)
	}
	return len(b), nil
}

func (l *netLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// pingDocker waits until cli answers.
func pingDocker(ctx context.Context, cli *docker.Client, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := cli.PingWithContext(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Stop releases this run's use; the last user shuts the builder down. It
// takes no ctx so it works after Ctrl+C.
func (b *QBuilder) Stop() {
	b.once.Do(func() {
		if b.releaseRev != nil {
			defer b.releaseRev()
		}
		if b.stopServe != nil {
			b.stopServe()
		}
		if b.ssh != nil {
			b.ssh.Close()
		}
		if b.hold == nil {
			return
		}
		_, users, _ := qbuilderLock()
		stopped := releaseShared(b.hold, func() {
			// Drop the root overlay so the next boot starts from the image.
			defer func() {
				if dir, err := qbuilderDir(); err == nil {
					if err := dropBuilderOverlays(dir); err != nil {
						ui.Sub(b.log, "removing %s's overlay: %v", QBuilderName, err)
					}
				}
			}()
			if _, ok := vmAlive(b.run); !ok {
				vmCleanup(b.run)
				return
			}
			t := time.Now()
			if err := stopQBuilder(context.Background(), b.run, 60*time.Second); err != nil {
				ui.Sub(b.log, "stopping %s: %v", QBuilderName, err)
			} else {
				ui.Sub(b.log, "%s stopped in %s", QBuilderName, ui.Dur(time.Since(t)))
			}
		})
		if !stopped {
			if n := len(sharedUsers(users)); n > 0 {
				ui.Sub(b.log, "%s keeps running for %d other %s", QBuilderName, n, map[bool]string{true: "run", false: "runs"}[n == 1])
			}
		}
	})
}

// DeleteQBuilder stops the builder and removes its data disk (the layer
// cache) and logs. Call it holding EngineQBuilder's lock exclusively.
func DeleteQBuilder(ctx context.Context) error {
	if run, err := vmRuntimeDir(builderRunName(QBuilderName)); err == nil {
		if err := stopQBuilder(ctx, run, 30*time.Second); err != nil {
			return err
		}
	}
	dir, err := qbuilderDir()
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// VMEngine is the vm backend's engine session: Cli builds on the host's
// engine (ViaHost) or the builder's (ViaBuilder); disks are always made in
// the builder, booted on demand.
type VMEngine struct {
	Cli  *docker.Client
	Desc string
	Via  string

	log        io.Writer
	b          *QBuilder
	hostUnlock func() // EngineHost's (ViaHost), until ReleaseHost
}

// ConnectVM uses the host's engine unless there is none, it does not answer
// or $VMCHAMP_ENGINE is "vm"; else the builder VM. The host engine is held
// under EngineHost's lock until ReleaseHost or Close.
func ConnectVM(ctx context.Context, log io.Writer) (*VMEngine, error) {
	return ConnectVMFor(ctx, log, "")
}

// ConnectVMFor is ConnectVM for the bases of a machine of the GOARCH arch
// ("" the host's): an emulated arch's always build in the builder, which
// runs its programs (QBuilder.Emulate); the host is never changed for it.
func ConnectVMFor(ctx context.Context, log io.Writer, arch string) (*VMEngine, error) {
	e := &VMEngine{log: log}
	if !BuildInVM() && !Emulated(arch) {
		cli, err := NewClient(ctx)
		if err == nil {
			unlock, err := LockHost(ctx, log, cli)
			if err != nil {
				return nil, err
			}
			e.hostUnlock = unlock
			e.Cli, e.Desc, e.Via = cli, cli.Endpoint(), ViaHost
			return e, nil
		}
		ok, err2 := useBuilder(err, DetectVMHost().OK())
		if !ok {
			return nil, err2
		}
		if errors.Is(err, ErrNoEngine) {
			ui.Sub(log, "no container engine on the host, building in the VM %s", QBuilderName)
		} else {
			ui.Sub(log, "the host's engine does not answer (%s), building in the VM %s", DownReason(err), QBuilderName)
		}
	}
	b, err := e.Builder(ctx)
	if err != nil {
		return nil, err
	}
	if err := b.Emulate(ctx, arch); err != nil {
		e.Close()
		return nil, err
	}
	e.Cli, e.Desc, e.Via = b.Client(), "the VM "+QBuilderName, ViaBuilder
	return e, nil
}

// Builder starts the builder on first use (after EngineHost's lock, see Engine).
func (e *VMEngine) Builder(ctx context.Context) (*QBuilder, error) {
	if e.b != nil {
		return e.b, nil
	}
	b, err := StartQBuilder(ctx, e.log)
	if err != nil {
		return nil, err
	}
	e.b = b
	return b, nil
}

// ReleaseHost releases EngineHost once the host's engine is no longer
// needed; Cli must not be used after. No-op if not held.
func (e *VMEngine) ReleaseHost() {
	if e.hostUnlock != nil {
		e.hostUnlock()
		e.hostUnlock = nil
	}
}

// hostLocked tells whether the session holds EngineHost.
func (e *VMEngine) hostLocked() bool { return e.hostUnlock != nil }

// Close releases the builder (the last user stops it) and the host's engine.
func (e *VMEngine) Close() {
	if e.b != nil {
		e.b.Stop()
		e.b = nil
	}
	e.ReleaseHost()
}

// HasQBuilder tells whether the builder has a data disk or runs.
func HasQBuilder() bool {
	if _, ok := qbuilderAlive(); ok {
		return true
	}
	dir, err := qbuilderDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(dir)
	return err == nil
}
