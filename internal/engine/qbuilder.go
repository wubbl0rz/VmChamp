package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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

// The vm backend's builder: a QEMU VM running dockerd, shared by the
// vmchamp runs that build at the same time (each its own build container
// in its dockerd) and stopped by the last of them (lockShared, under
// EngineQBuilder's lock file). vda is a throwaway qcow2 overlay of this
// boot on the builder image's root (WP3; builderroot.go), vdb a
// persistent data disk with dockerd's data (the layer cache), the NIC a
// detached `vmchamp internal netd` (internet mode) with a forward of the runtime
// dir's ssh.sock to its sshd: the builder outlives the run that started
// it, for the others. Each run reaches dockerd by a streamlocal channel
// per connection behind a docker.sock of its own in
// $XDG_RUNTIME_DIR/vmchamp/builder.

// QBuilderName is the builder VM's name.
const QBuilderName = "vmchamp-builder-vm"

// qbuilderHost is its hostname; the login with docker and sudo is
// builderUser.
const qbuilderHost = "vmchamp-builder"

// The builder's sizes: see qbuilderCPUs and qbuilderMem.
const (
	qbuilderDataGiB   = 64
	qbuilderCPUsMax   = 8
	qbuilderMemMinMiB = 2048
	qbuilderMemMaxMiB = 4096
)

// qbuilderDocker is dockerd's socket in the builder.
const qbuilderDocker = "/run/docker.sock"

// Files of the runtime dir.
const (
	qbuilderNetSock = "net.sock"
	qbuilderSSHSock = "ssh.sock"
	qbuilderRevFile = "rev"
	// qbuilderReady says the boot is done (dockerd answers): qemu's pid
	// and the rev. A builder without it is one whose starter died.
	qbuilderReady = "ready"
)

// ensureBuilderImage makes the builder image if it is missing or
// outdated; a var for tests.
var ensureBuilderImage = EnsureBuilderImage

// qbuilderWantRev is the rev a running builder must be of to be used: a
// var for tests (their stand-in image has another).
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

// SSH is the builder's ssh, as user vmchamp.
func (b *QBuilder) SSH() *SSHTarget { return b.ssh }

// Client is the builder's dockerd.
func (b *QBuilder) Client() *docker.Client { return b.cli }

// Socket is this run's unix socket of the builder's dockerd.
func (b *QBuilder) Socket() string { return b.sock }

// qbuilderDir is <cache>/vmchamp/vm/builder: the data disk, the logs.
func qbuilderDir() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "builder"), nil
}

// The builder's logs in qbuilderDir, which DeleteQBuilder removes with
// them. The console's holds its last boot only: consoled writes it anew
// at each boot and cuts it at consoleMax to bridge.Old's name
// (console.log.1), so two files at most. netd appends to its own across
// boots, uncut (it logs little: its start, end and errors).
// BuilderLogCommand shows the console's, for errors.
const (
	qbuilderConsoleFile = "console.log"
	qbuilderNetdLog     = "netd.log"
	BuilderLogCommand   = "vmchamp logs --builder"
)

// BuilderConsoleLog is the builder VM's console log (vmchamp logs
// --builder), there or not.
func BuilderConsoleLog() (string, error) {
	dir, err := qbuilderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, qbuilderConsoleFile), nil
}

// BuilderNetLog is the builder VM's netd log (vmchamp logs
// --builder-net), there or not.
func BuilderNetLog() (string, error) {
	dir, err := qbuilderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, qbuilderNetdLog), nil
}

// qbuilderLock is EngineQBuilder's lock file, and the dir of its users
// (sharedUsers).
func qbuilderLock() (path, users string, err error) {
	dir, err := lockDir()
	if err != nil {
		return "", "", err
	}
	return enginePath(dir, EngineQBuilder), filepath.Join(dir, "qbuilder-users"), nil
}

// sockSeq tells this process's docker sockets apart.
var sockSeq atomic.Int64

// qbuilderSocket is a new docker.sock of this run for the builder: in the
// 0700 vmchamp runtime dir.
func qbuilderSocket() (string, error) {
	run, err := vmRuntimeDir(QBuilderName)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(run), "builder", fmt.Sprintf("docker-%d-%d.sock", os.Getpid(), sockSeq.Add(1))), nil
}

// qbuilderCPUs is min(8, the host's): builds side by side are each
// mostly one package manager, the disks one mkfs and tar each.
func qbuilderCPUs() int { return min(qbuilderCPUsMax, runtime.NumCPU()) }

// hostMemMiB is the host's memory (MemTotal); 0 if unknown. A var for
// tests.
var hostMemMiB = func() int { return int(runcfg.HostMemory() >> 20) }

// qbuilderMem is the builder's memory: a quarter of the host's, between
// 2 and 4 GiB. One build took about 1 GiB at its peak (dnf, dockerd, the
// page cache of a commit); three side by side fit in 4 GiB. Its memory
// is a memfd that QEMU only fills as the guest touches it and frees when
// it stops, which the last build does: a quarter leaves the host room
// for the machines that start meanwhile.
func qbuilderMem() int {
	return max(qbuilderMemMinMiB, min(qbuilderMemMaxMiB, hostMemMiB()/4))
}

// qbuilderSpec is the builder's boot: img's kernel and initrd, root (the
// boot's throwaway qcow2 overlay on img's root, newBuilderOverlay), the
// data disk, netd's socket in runDir, pub on the command line.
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
			// Thrown away after the boot: QEMU may ignore the flushes.
			{Path: root, Format: FormatQcow2, Serial: vmRootSerial, NoFlush: true},
			{Path: data, Serial: builderDataSerial},
		},
		NetSocket:  filepath.Join(runDir, qbuilderNetSock),
		RuntimeDir: runDir,
		ConsoleLog: console,
		ConsoleCap: true, // a Dockerfile runs as root in it
	}, nil
}

// qbuilderNetdArgs is the builder's `vmchamp internal netd`: internet on the
// network w, the forward of runDir's ssh.sock to its sshd, the log in
// dir.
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

// qbuilderAlive is the rev of a running builder, if one runs. It makes
// no dir.
func qbuilderAlive() (rev string, running bool) {
	_, run := vmRuntimePath(QBuilderName)
	if _, ok := vmAlive(run); !ok {
		return "", false
	}
	b, _ := os.ReadFile(filepath.Join(run, qbuilderRevFile))
	return strings.TrimSpace(string(b)), true
}

// qbuilderUsable tells whether the builder in runDir can be used as it
// is: qemu and netd run, its boot finished (the ready file names this
// qemu) and it is of rev want.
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

// StartQBuilder is this run's use of the builder: the one running, or
// booted now (making its image first if needed) if none runs, half
// started or of another rev; it returns once dockerd answers. Runs build
// side by side in it; Stop lets go, the last one stops it.
func StartQBuilder(ctx context.Context, log io.Writer) (*QBuilder, error) {
	run, err := vmRuntimeDir(QBuilderName)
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
	// The image of this rev stays while this run may boot or use it, also
	// while it waits for a builder of another rev to be done.
	if b.releaseRev, err = useBuilderRev(dir, qbuilderWantRev()); err != nil {
		return nil, err
	}
	sshSock := filepath.Join(run, qbuilderSSHSock)
	b.ssh = &SSHTarget{User: builderUser, KeyFile: key, AnyHostKey: true, Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sshSock)
	}}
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

// bootQBuilder boots the builder in run, with EngineQBuilder's lock
// exclusive: whatever runs there goes first (a builder of another rev,
// or one half started by a run that died), then it boots and waits for
// a login on t and for dockerd. It writes the ready file last; on an
// error it stops what it started.
func bootQBuilder(ctx context.Context, log io.Writer, run, dir, pub string, t *SSHTarget) error {
	// Before the image: a new one may replace the disk it runs on.
	if rev, ok := qbuilderAlive(); ok {
		ui.Sub(log, "stopping %s (rev %s): not usable as it is", QBuilderName, rev)
		if err := vmStop(ctx, run, 30*time.Second); err != nil {
			return err
		}
	}
	vmCleanup(run) // a netd left over
	// No builder runs on them now (EngineQBuilder's lock is ours).
	if err := dropBuilderOverlays(dir); err != nil {
		return err
	}
	run, err := vmRuntimeDir(QBuilderName)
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
			vmStop(context.Background(), run, 30*time.Second)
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
	// dockerd, before the others are let in.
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

// qbuilderBusy says who keeps a run waiting for the builder's lock at
// path: the run that starts or stops it, or those that build in it.
func qbuilderBusy(path string) string {
	_, users, err := qbuilderLock()
	if err != nil {
		users = ""
	}
	return qbuilderBusyIn(path, users)
}

// qbuilderBusyIn is qbuilderBusy with the users in dir.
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

// serveDocker serves the builder's dockerd at remote on b.sock and
// connects to it once it answers.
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

// logrusTo sends gvisor-tap-vsock's logrus, as the netd command does,
// to w at warn level: not the terminal (it reports each disconnect).
func logrusTo(w io.Writer) {
	logrus.SetLevel(logrus.WarnLevel)
	logrus.SetOutput(w)
}

// netLog is netd's log file; writes after Close are dropped (logrus may
// still write).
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

// Stop ends this run's use of the builder: its docker socket and ssh go,
// and if no other run uses the builder (or waits for it), it is shut down
// (QMP powerdown). Also after Ctrl+C: it does not take a ctx.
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
			// Its root's overlay goes after it: the next boot starts
			// from the image.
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
			if err := vmStop(context.Background(), b.run, 60*time.Second); err != nil {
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

// DeleteQBuilder stops a builder left running and removes its data disk,
// with the layer cache, and its logs. Call it under EngineQBuilder's Lock
// (exclusive: no run uses it then).
func DeleteQBuilder(ctx context.Context) error {
	if run, err := vmRuntimeDir(QBuilderName); err == nil {
		if err := vmStop(ctx, run, 30*time.Second); err != nil {
			return err
		}
	}
	dir, err := qbuilderDir()
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// VMEngine is the vm backend's engine session (ConnectVM): Cli builds,
// on the host's engine (Via ViaHost) or the builder's (ViaBuilder); the
// disks are always made in the builder, booted on demand.
type VMEngine struct {
	Cli  *docker.Client
	Desc string
	Via  string

	log        io.Writer
	b          *QBuilder
	hostUnlock func() // EngineHost's (ViaHost), until ReleaseHost
}

// ConnectVM is Connect for the vm backend: the host's engine, unless
// there is none, its default socket does not answer or $VMCHAMP_ENGINE is
// "vm", else the QEMU builder (where QEMU VMs run). Other vmchamp runs
// that connect to the same engine wait (Lock) on the host's (EngineHost)
// until ReleaseHost or Close; the builder they share (StartQBuilder).
func ConnectVM(ctx context.Context, log io.Writer) (*VMEngine, error) {
	e := &VMEngine{log: log}
	if !BuildInVM() {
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
	e.Cli, e.Desc, e.Via = b.Client(), "the VM "+QBuilderName, ViaBuilder
	return e, nil
}

// Builder is the session's use of the builder, from its first use on
// (StartQBuilder; after EngineHost's lock, see Engine).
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

// ReleaseHost lets other runs use the host's engine (EngineHost), once
// this session no longer needs it; Cli is not to be used after it.
// Without the host's engine, or once released, it does nothing.
func (e *VMEngine) ReleaseHost() {
	if e.hostUnlock != nil {
		e.hostUnlock()
		e.hostUnlock = nil
	}
}

// hostLocked tells whether the session holds EngineHost.
func (e *VMEngine) hostLocked() bool { return e.hostUnlock != nil }

// Close lets go of the builder (the last run stops it) and of the host's
// engine.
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
