package main

// vmchamp internal netd: the user-mode network of one vm machine (package
// netd), or of a container in any network mode but closed. Hidden; started
// per machine before its QEMU, or after its container started.
//
// Two processes. This one, the keeper, holds what reaches the host: the
// engine client, the logs, the record of blocks, the claims of the forward
// ports, the sockets' names. It looks at no guest traffic. All of that is
// done by its child, vmchamp internal netd-caged (netdcaged.go), confined
// (engine.NetdConfine). They live and end together; whoever starts the
// keeper again (start, the bridge) gets a new pair. How they talk:
// netdwire.go.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// netdQuit is how long the caged netd has to save its record and end;
// killHelpers gives the keeper 2 s.
const netdQuit = 1500 * time.Millisecond

// ctrNetSock is a container's frame socket in its runtime dir: the keeper
// connects the tap client to the caged netd there, as QEMU to --socket.
const ctrNetSock = "net.sock"

// runNetd serves the VM connected to --socket (QEMU's -netdev stream) until
// it disconnects, or the container --container through its tap client
// (engine.ServeContainer) until it stops. --network is the guest network
// (netd.Network) the engine chose for the machine.
func runNetd(ctx context.Context, args []string) error {
	fl := newFlags("internal netd")
	sock := fl.String("socket", "", "the unix socket QEMU connects to")
	ctr := fl.String("container", "", "serve this container's tap client (vmchamp internal tap, exec'd through the engine) instead of --socket")
	host := fl.String("engine", "", "the engine's endpoint (with --container)")
	network := fl.String("network", netd.Default.String(), "the guest network, an IPv4 /24: netd at .1, the guest at .15")
	mode := fl.String("mode", "internet", "all (the host's 127.0.0.1 at the network's .254), internet (public addresses only) or filtered (by the rules; the host's 127.0.0.1 at .254 for rules for host)")
	ctl := fl.String("control", "", "a unix socket for the network mode, the names and the blocks")
	logPath := fl.String("log", "", "the log file, appended to (default stderr)")
	denyPath := fl.String("deny-log", "", "the log of refusals, appended to (default the log), as the project bridge log")
	rulesPath := fl.String("rules", "", "the rules file of network filtered (--mode, or a switch to it later), read again when it changes")
	mtu := fl.Int("mtu", netd.MTU, "the guest's MTU (with QEMU's virtio-net host_mtu)")
	var forwardArgs []string
	fl.Func("forward", "LOCAL=GUEST, as 127.0.0.1:2222=22 or /path/ssh.sock=22; repeatable", func(s string) error {
		forwardArgs = append(forwardArgs, s)
		return nil
	})
	var forwardFDArgs []string
	fl.Func("forward-fd", "FD@LOCAL=GUEST, as 3@127.0.0.1:2222=22: forward the inherited TCP socket FD, which the caller bound to LOCAL (netd.BindLoopback); repeatable", func(s string) error {
		forwardFDArgs = append(forwardFDArgs, s)
		return nil
	})
	parseFlags(fl, args)
	if (*sock == "") == (*ctr == "") || fl.NArg() != 0 {
		commandError(fl.Name(), "want --socket or --container, and no arguments")
	}
	if *ctr != "" && *ctl == "" {
		commandError(fl.Name(), "--container needs --control")
	}
	if *host != "" {
		engine.UseEndpoint(engine.Endpoint{Host: *host, Source: "--engine"})
	}
	gnet, err := netd.ParseNetwork(*network)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	switch *mode {
	case "all", "internet":
	case "filtered":
		if *rulesPath == "" {
			commandError(fl.Name(), "--mode filtered needs --rules")
		}
	default:
		commandError(fl.Name(), "--mode is all, internet or filtered")
	}

	k := &netdKeeper{}
	defer k.close()
	// In every mode: other machines' host alias must not reach this
	// machine's ssh forward either.
	portsDir, err := engine.PortsDir()
	if err != nil {
		return fmt.Errorf("the registry of forward ports: %w", err)
	}
	ports := netd.NewPorts(portsDir)
	for _, s := range forwardArgs {
		f, err := netd.ParseForward(s, gnet)
		if err != nil {
			commandError(fl.Name(), "%v", err)
		}
		ln, release, err := netd.ListenForward(f, ports)
		if err := k.forward(f, ln, release, err); err != nil {
			return err
		}
	}
	for _, s := range forwardFDArgs {
		fd, f, err := netd.ParseForwardFD(s, gnet)
		if err != nil {
			commandError(fl.Name(), "%v", err)
		}
		ln, release, err := netd.ListenForwardFD(fd, f, ports)
		if err := k.forward(f, ln, release, err); err != nil {
			return err
		}
	}

	logFile := os.Stderr
	if *logPath != "" {
		if logFile, err = openAppend(*logPath); err != nil {
			return err
		}
		defer logFile.Close()
	}
	k.log = netdLogTo(logFile)
	k.deny = logFile
	if *denyPath != "" {
		// The project's bridge log, rotated by the bridge and here.
		f, err := bridge.OpenLog(*denyPath, maxBridgeLog)
		if err != nil {
			return err
		}
		defer f.Close()
		k.deny = f
	}

	// The caged netd's log is the file itself, appended to by both.
	args = append(k.args, "--network", gnet.String(), "--mode", *mode, "--mtu", strconv.Itoa(*mtu), "--log-fd", k.pass(logFile))
	for _, d := range engine.PortsDirs() {
		args = append(args, "--ports", d)
	}
	netSock := *sock
	if *ctr != "" {
		netSock = filepath.Join(filepath.Dir(*ctl), ctrNetSock)
		args = append(args, "--again")
	}
	if *ctl != "" {
		fd, err := k.socket(*ctl)
		if err != nil {
			return err
		}
		args = append(args, "--control-fd", fd)
	}
	fd, err := k.socket(netSock)
	if err != nil {
		return err
	}
	args = append(args, "--socket-fd", fd)
	filesDir := ""
	if *rulesPath != "" {
		k.record = blocks.Path(*rulesPath)
		filesDir = filepath.Join(filepath.Dir(netSock), "netd-files")
		if k.files, err = newNetdCopies(filesDir, *rulesPath); err != nil {
			return fmt.Errorf("the rules for the caged netd: %w", err)
		}
		args = append(args, "--rules", k.files.rules(), "--distro", settingsDistro(project.SettingsOfRules(*rulesPath)).Name)
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 1)
	if err := k.start(ctx, engine.NetdConfine(filesDir), args, func(err error) { ended <- err; cancel() }); err != nil {
		return err
	}
	select {
	case <-k.ready:
	case err := <-ended:
		if err == nil && ctx.Err() == nil {
			err = errors.New("the caged netd ended before it served")
		}
		return err
	}
	if err := k.publish(); err != nil {
		cancel()
		<-ended
		return err
	}
	if *ctr != "" {
		k.log("serving the container " + *ctr)
		err := engine.ServeContainer(ctx, func() (net.Conn, error) { return net.Dial("unix", netSock) }, *ctr, gnet, *mtu, k.log)
		cancel()
		cerr := <-ended
		k.log("done with the container")
		return errors.Join(err, cerr)
	}
	k.log("listening on " + *sock + ", network " + gnet.String())
	err = <-ended
	k.log("the VM is gone")
	return err
}

// netdKeeper is what the keeper holds for the caged netd.
type netdKeeper struct {
	log    func(string)
	deny   io.Writer
	record string      // the record of blocks' file; "": none
	files  *netdCopies // nil: no rules

	args   []string   // the caged netd's, so far
	extra  []*os.File // its fds from 3 on; 3 is its end of the wire
	socks  []string   // the sockets' names, once it serves
	undo   []func()
	ready  chan struct{}
	onceUp sync.Once
	kill   func() // ends the caged netd at once
	stale  string // why the copies cannot be renewed, said once
}

// netdWireFD is the caged netd's end of the wire to the keeper.
const netdWireFD = 3

// pass hands f to the caged netd and tells its fd there.
func (k *netdKeeper) pass(f *os.File) string {
	k.extra = append(k.extra, f)
	return strconv.Itoa(netdWireFD + len(k.extra))
}

// passListener hands ln's socket to the caged netd and closes it here.
func (k *netdKeeper) passListener(ln net.Listener) (string, error) {
	if u, ok := ln.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false)
	}
	defer ln.Close()
	f, err := ln.(interface{ File() (*os.File, error) }).File()
	if err != nil {
		return "", err
	}
	k.undo = append(k.undo, func() { f.Close() })
	return k.pass(f), nil
}

func (k *netdKeeper) forward(f netd.Forward, ln net.Listener, release func(), err error) error {
	if err != nil {
		return err
	}
	if release != nil {
		k.undo = append(k.undo, release)
	}
	if strings.Contains(f.Local, "/") {
		k.undo = append(k.undo, func() { os.Remove(f.Local) })
	}
	fd, err := k.passListener(ln)
	if err != nil {
		return fmt.Errorf("forward %s: %w", f, err)
	}
	k.args = append(k.args, "--listen", fd+"@"+f.String())
	return nil
}

// socket listens for the caged netd on path, which gets its name only once
// it serves (publish): who waits for the socket finds it answered.
func (k *netdKeeper) socket(path string) (string, error) {
	os.Remove(path + "~")
	ln, err := net.Listen("unix", path+"~")
	if err != nil {
		return "", err
	}
	k.undo = append(k.undo, func() { os.Remove(path + "~"); os.Remove(path) })
	k.socks = append(k.socks, path)
	return k.passListener(ln)
}

func (k *netdKeeper) publish() error {
	for _, p := range k.socks {
		if err := os.Rename(p+"~", p); err != nil {
			return err
		}
	}
	return nil
}

func (k *netdKeeper) close() {
	for _, f := range k.undo {
		f()
	}
	if k.files != nil {
		k.files.remove()
	}
}

// start runs the caged netd until it ends or ctx does; ended gets why.
func (k *netdKeeper) start(ctx context.Context, p engine.ConfineProfile, args []string, ended func(error)) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	wireR, wireW, err := os.Pipe()
	if err != nil {
		return err
	}
	argv := engine.NetdCageCommand(p, self, append([]string{"internal", "netd-caged"}, args...))
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = netdCagedEnv(os.Environ())
	cmd.Dir = "/"
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = append([]*os.File{wireW}, k.extra...)
	cmd.SysProcAttr = engine.NetdCageAttr()
	back, err := cmd.StdinPipe() // answers; its end ends the caged netd
	if err != nil {
		return err
	}
	k.ready = make(chan struct{})
	started := make(chan error)
	go func() {
		// The parent death signal is the thread's: it stays.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		wireW.Close()
		started <- err
		if err != nil {
			return
		}
		read := make(chan struct{})
		k.kill = func() { cmd.Process.Kill() }
		go func() { k.serve(wireR, back); close(read) }()
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			back.Close()
			select {
			case <-done:
			case <-time.After(netdQuit):
				cmd.Process.Kill()
			}
		})
		err = cmd.Wait()
		close(done)
		stop()
		<-read // its last lines and record
		if err != nil {
			err = fmt.Errorf("the caged netd: %w", err)
		}
		ended(err)
	}()
	if err := <-started; err != nil {
		wireR.Close()
		return fmt.Errorf("the caged netd: %w", err)
	}
	return nil
}

// serve does what the caged netd asks on the wire, until its end. What
// comes is not trusted: it goes into k's own files only, capped.
func (k *netdKeeper) serve(r io.ReadCloser, back io.Writer) {
	defer r.Close()
	for {
		t, b, err := readNetdMsg(r)
		if err != nil {
			if err != io.EOF {
				k.log("the caged netd: " + err.Error()) // it ends: a broken wire
			}
			return
		}
		switch t {
		case netdMsgReady:
			k.onceUp.Do(func() { close(k.ready) })
		case netdMsgDeny:
			line := oneLogLine(string(b))
			if k.files != nil {
				line = k.files.realPaths(line)
			}
			io.WriteString(k.deny, line+"\n")
		case netdMsgSync:
			if k.files != nil {
				if err := k.files.sync(); err != nil {
					// It would go on by rules the user changed: no network then.
					k.log("the caged netd's copy of the rules cannot be renewed, ending it: " + err.Error())
					if k.kill != nil {
						k.kill()
					}
					return
				}
				why := ""
				if k.files.stale != nil {
					why = k.files.stale.Error()
				}
				if why != "" && why != k.stale {
					k.log("the caged netd's copy of the rules cannot be renewed, nothing is allowed until it can: " + why)
				}
				k.stale = why
			}
			back.Write([]byte{netdMsgSync})
		case netdMsgRecord, netdMsgClear:
			if k.record == "" {
				continue
			}
			if t == netdMsgRecord {
				err = blocks.WriteFile(k.record, b)
			} else if err = os.Remove(k.record); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err != nil {
				k.log("blocks " + k.record + ": " + err.Error())
			}
		}
	}
}

// netdCagedEnv is the caged netd's environment: no ssh agent, D-Bus, token
// or path of the user's, only what the Go runtime and the log's times take.
func netdCagedEnv(env []string) []string {
	out := []string{}
	for _, e := range env {
		switch n, _, _ := strings.Cut(e, "="); n {
		case "TZ", "GODEBUG", "GOTRACEBACK", "GOMAXPROCS", "GOMEMLIMIT", "GOGC":
			out = append(out, e)
		}
	}
	return out
}

// oneLogLine is s without control chars, for a log a terminal may show.
func oneLogLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return '?'
		}
		return r
	}, s)
}

// netdLogTo is netd's log function to w.
func netdLogTo(w io.Writer) func(string) {
	var mu sync.Mutex
	return func(s string) {
		mu.Lock()
		defer mu.Unlock()
		io.WriteString(w, netdLogLine(s)+"\n")
	}
}

func netdLogLine(s string) string { return time.Now().Format(time.RFC3339) + " netd: " + s }

func openAppend(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
}
