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
)

// usernsSysctlFile is usernsSysctl's file; a var for tests.
var usernsSysctlFile = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

// usernsRestricted tells whether AppArmor restricts unprivileged user
// namespaces (the sysctl is 1).
func usernsRestricted() bool {
	b, err := os.ReadFile(usernsSysctlFile)
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// appArmorProfilesDir lists the loaded profiles, a dir per profile with
// its name in the file "name"; a var for tests.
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

// probeOnce runs the probe once per vmchamp run and binary.
var probeOnce sync.Map // bin -> func() error

// probeVirtiofsd starts bin, a virtiofsd, with its namespace sandbox on
// its own dir, read-only, for a moment: nil once it has entered the
// sandbox (a child of it has that dir for its root, as sandboxRootIs
// checks), else why not (what it said before it ended). It writes
// nothing: the listening socket is an unnamed one (Linux binds it in
// the abstract namespace), handed over by --fd.
func probeVirtiofsd(ctx context.Context, bin string) error {
	f, _ := probeOnce.LoadOrStore(bin, sync.OnceValue(func() error { return probeVirtiofsdNow(ctx, bin) }))
	return f.(func() error)()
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
	cmd.Process.Kill()
	<-exited
	if err == nil {
		return nil
	}
	if s := lastLine(out.String()); s != "" {
		return errors.New(s)
	}
	return fmt.Errorf("its sandbox: %w", err)
}

// lastLine is the last line of s that says something, without
// virtiofsd's log prefix ("[time ERROR virtiofsd] ").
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

// HasLandlock tells whether this kernel has Landlock on.
func HasLandlock() bool { return LandlockABI() > 0 }

// LandlockABI is the Landlock ABI this kernel has, 0 for none (not
// built in, or not in lsm=).
func LandlockABI() int {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0
	}
	return int(abi)
}
