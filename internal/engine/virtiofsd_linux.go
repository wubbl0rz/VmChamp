package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// usernsSysctlFile is usernsSysctl's file; a var for tests.
var usernsSysctlFile = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

// usernsRestricted tells whether AppArmor restricts unprivileged user
// namespaces (the sysctl is 1).
func usernsRestricted() bool {
	b, err := os.ReadFile(usernsSysctlFile)
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// appArmorProfilesDir has a dir per loaded profile, its name in "name"; a var for tests.
var appArmorProfilesDir = "/sys/kernel/security/apparmor/policy/profiles"

// appArmorProfileLoaded tells whether AppArmor has AppArmorProfileName
// loaded; ok false if the list cannot be read.
func appArmorProfileLoaded() (loaded, ok bool) {
	es, err := os.ReadDir(appArmorProfilesDir)
	if err != nil {
		return false, false
	}
	read := false
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(appArmorProfilesDir, e.Name(), "name"))
		if err != nil {
			continue
		}
		read = true
		if strings.TrimSpace(string(b)) == AppArmorProfileName {
			return true, true
		}
	}
	return false, read || len(es) == 0
}

// probeWait bounds probeVirtiofsd.
const probeWait = 5 * time.Second

// probeResults are the probes' results of this run, by binary.
var (
	probeMu      sync.Mutex
	probeResults = map[string]error{}
)

// probeVirtiofsd briefly runs virtiofsd bin with --sandbox=namespace,
// read-only on its own dir: nil once a child has that dir as its root
// (sandboxRootIs), else what it said before it ended. It writes nothing:
// the socket is an abstract one handed over by --fd. Cached per run and
// binary, except a probe that ctx cut short.
func probeVirtiofsd(ctx context.Context, bin string) error {
	probeMu.Lock()
	defer probeMu.Unlock()
	if err, ok := probeResults[bin]; ok {
		return err
	}
	err := probeVirtiofsdNow(ctx, bin)
	if ctx.Err() == nil {
		probeResults[bin] = err
	}
	return err
}

func probeVirtiofsdNow(ctx context.Context, bin string) error {
	dir := filepath.Dir(bin)
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	ln := os.NewFile(uintptr(fd), "probe")
	defer ln.Close()
	// An empty address: Linux picks an abstract one (autobind).
	if err := unix.Bind(fd, &unix.SockaddrUnix{}); err != nil {
		return err
	}
	if err := unix.Listen(fd, 1); err != nil {
		return err
	}
	var out bytes.Buffer
	cmd := exec.Command(bin, "--fd=3", "--shared-dir="+dir, "--sandbox=namespace", "--readonly", "--log-level=error")
	cmd.ExtraFiles = []*os.File{ln}
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	pid := cmd.Process.Pid
	err = waitFor(ctx, probeWait, exited, func() bool { return sandboxRootIs(pid, d) })
	// Its sandbox's child first: it is pid 1 of a pid namespace of its own.
	for _, c := range procChildren(pid) {
		unix.Kill(c, unix.SIGKILL)
	}
	// Then its whole session (Setsid: pgid = pid), children forked since.
	unix.Kill(-pid, unix.SIGKILL)
	cmd.Process.Kill()
	<-exited
	if err == nil {
		return nil
	}
	// Cut short: say so, not what it managed to say meanwhile.
	if ctx.Err() != nil {
		return fmt.Errorf("its sandbox: %w", ctx.Err())
	}
	if s := lastLine(out.String()); s != "" {
		return errors.New(s)
	}
	return fmt.Errorf("its sandbox: %w", err)
}

// lastLine is s's last line without virtiofsd's "[time ERROR virtiofsd] " prefix.
func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(ls[len(ls)-1])
	if i := strings.Index(l, "] "); strings.HasPrefix(l, "[") && i > 0 {
		l = l[i+2:]
	}
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return l
}

// shareFiles is how many files the virtiofsd of a share may keep open: it
// inherits this process's hard limit. 0 if unknown.
func shareFiles() uint64 {
	var l unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &l); err != nil {
		return 0
	}
	return min(l.Max, virtiofsdMaxFiles)
}

// HasLandlock tells whether this kernel has Landlock on.
func HasLandlock() bool { return LandlockABI() > 0 }

// LandlockABI is the kernel's Landlock ABI, 0 if not built in or not in lsm=.
func LandlockABI() int {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0
	}
	return int(abi)
}
