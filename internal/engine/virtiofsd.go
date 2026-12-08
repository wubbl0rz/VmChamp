package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// VirtiofsdSandbox is how the virtiofsd of vm machines is sandboxed:
// config.VirtiofsdNamespace (its own namespace sandbox) or
// config.VirtiofsdConfine (vmchamp internal confine, no namespaces). main sets it
// from vmchamp's config (virtiofsd_sandbox).
var VirtiofsdSandbox = config.VirtiofsdNamespace

// confined tells whether virtiofsd runs under vmchamp internal confine.
func confined() bool { return VirtiofsdSandbox == config.VirtiofsdConfine }

// AppArmor's restriction of unprivileged user namespaces (Ubuntu 23.10
// and later): an unconfined program that makes a user namespace lands in
// the profile unprivileged_userns, without capabilities or mounts there.
const (
	usernsSysctl = "kernel.apparmor_restrict_unprivileged_userns"
	// AppArmorProfileName is the name of the profile vmchamp prints, and
	// AppArmorProfileFile where the one-liner puts it.
	AppArmorProfileName = "vmchamp-virtiofsd"
	AppArmorProfileFile = "/etc/apparmor.d/" + AppArmorProfileName
)

// Userns is what CheckUserns found about virtiofsd's namespace sandbox.
type Userns int

const (
	// UsernsFree: the host does not restrict user namespaces.
	UsernsFree Userns = iota
	// UsernsAllowed: it does, but virtiofsd may make one (the AppArmor
	// profile; seen by a probe, or by the profile loaded where the
	// probe could not run yet).
	UsernsAllowed
	// UsernsBlocked: it does, and virtiofsd may not.
	UsernsBlocked
	// UsernsUnknown: it does; whether virtiofsd may is not known yet
	// (no virtiofsd to probe before the first start, and the loaded
	// profiles not readable).
	UsernsUnknown
)

// UsernsCheck is CheckUserns' result.
type UsernsCheck struct {
	State Userns
	// Probe is how virtiofsd's probe failed (UsernsBlocked): its last
	// words. "" if none ran.
	Probe string
}

// usernsHost is what usernsVerdict looks at; fakes in the tests.
type usernsHost struct {
	// restricted reads the sysctl: whether it is on.
	restricted func() bool
	// virtiofsd is the binary to probe, "" if there is none (yet).
	virtiofsd string
	// probe runs virtiofsd's namespace sandbox for a moment: nil if it
	// works.
	probe func(bin string) error
	// profileLoaded tells whether AppArmor has the profile
	// AppArmorProfileName; ok false if it cannot tell.
	profileLoaded func() (loaded, ok bool)
}

// usernsVerdict: no restriction, no probe; else virtiofsd's own probe if
// it is there, else the loaded profiles.
func usernsVerdict(h usernsHost) UsernsCheck {
	if !h.restricted() {
		return UsernsCheck{State: UsernsFree}
	}
	if h.virtiofsd != "" {
		if err := h.probe(h.virtiofsd); err != nil {
			return UsernsCheck{State: UsernsBlocked, Probe: err.Error()}
		}
		return UsernsCheck{State: UsernsAllowed}
	}
	loaded, ok := h.profileLoaded()
	switch {
	case !ok:
		return UsernsCheck{State: UsernsUnknown}
	case loaded:
		return UsernsCheck{State: UsernsAllowed}
	}
	return UsernsCheck{State: UsernsBlocked}
}

// CheckUserns tells whether virtiofsd's namespace sandbox works on this
// host. extract: the embedded tools are extracted first (start, setup),
// so the probe runs; else (status) only if they are there already. It
// probes only where AppArmor restricts user namespaces.
func CheckUserns(ctx context.Context, extract bool) UsernsCheck {
	t := lookVMTools()
	if extract {
		t = vmToolsNow()
	}
	h := usernsHost{
		restricted:    usernsRestricted,
		probe:         func(bin string) error { return probeVirtiofsd(ctx, bin) },
		profileLoaded: appArmorProfileLoaded,
	}
	if t.virtiofsd != "" && isExecFile(t.virtiofsd) {
		h.virtiofsd = t.virtiofsd
	}
	return usernsVerdict(h)
}

func isExecFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

// VirtiofsdReady is start's (and setup's) check, before anything is
// built: nil if the virtiofsd of vm machines can run here as
// virtiofsd_sandbox says; else why not and what to do. It extracts the
// embedded tools.
func VirtiofsdReady(ctx context.Context) error {
	if confined() {
		if !HasLandlock() {
			return errors.New("virtiofsd_sandbox=confine needs Landlock (Linux 5.13 or newer, with landlock in the boot's lsm= list): without it virtiofsd would run with no file limit at all")
		}
		return nil
	}
	c := CheckUserns(ctx, true)
	if c.State != UsernsBlocked && c.State != UsernsUnknown {
		return nil
	}
	msg := "vm machines cannot start here: " + UsernsProblem(c)
	return errors.New(msg + "\n" + indentLines(UsernsFix()))
}

// UsernsProblem is what is wrong where c is UsernsBlocked (or Unknown),
// in one line.
func UsernsProblem(c UsernsCheck) string {
	s := "AppArmor refuses virtiofsd (it serves /work and the home) the user namespace of its sandbox (" +
		usernsSysctl + "=1, the default since Ubuntu 23.10)"
	if c.State == UsernsUnknown {
		s = "AppArmor restricts user namespaces here (" + usernsSysctl + "=1, the default since Ubuntu 23.10): virtiofsd (it serves /work and the home) needs one for its sandbox, unless an AppArmor profile allows it"
	}
	if c.Probe != "" {
		s += " (virtiofsd: " + c.Probe + ")"
	}
	return s
}

// AppArmorInstallLine installs the profile vmchamp wrote to its cache
// (WriteAppArmorProfile); sudo asks for the password.
func AppArmorInstallLine() string {
	p, err := appArmorCopyPath()
	if err != nil {
		p = AppArmorProfileName + ".apparmor"
	}
	return "sudo cp " + shellPath(p) + " " + AppArmorProfileFile + " && sudo apparmor_parser -r " + AppArmorProfileFile
}

// shellPath is p for a shell line: ~/ for the home, quoted only if it
// must be.
func shellPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") && plainShellRe.MatchString(p[len(home):]) {
		return "~" + p[len(home):]
	}
	if plainShellRe.MatchString(p) {
		return p
	}
	return shq.Quote(p)
}

// plainShellRe is a path a shell takes as is.
var plainShellRe = regexp.MustCompile(`^[A-Za-z0-9._/+=:@,-]+$`)

// appArmorCopyPath is where vmchamp writes the profile for the user to
// install: in its cache, next to the vm tools.
func appArmorCopyPath() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, AppArmorProfileName+".apparmor"), nil
}

// WriteAppArmorProfile writes the profile (AppArmorProfile) to the cache
// for AppArmorInstallLine. Best effort: without virtiofsd there is no
// profile yet, and the line then fails on the missing file.
func WriteAppArmorProfile() {
	s, err := AppArmorProfile()
	if err != nil {
		return
	}
	if p, err := appArmorCopyPath(); err == nil {
		os.WriteFile(p, []byte(s), 0o644)
	}
}

// appArmorHint writes the profile and returns the line that installs it.
func appArmorHint() string {
	WriteAppArmorProfile()
	return AppArmorInstallLine()
}

// ConfineCommand sets the weaker sandbox.
var ConfineCommand = "vmchamp self config virtiofsd_sandbox=" + config.VirtiofsdConfine

// sysctlNote is the sysctl, not recommended.
const sysctlNote = "not recommended: sudo sysctl " + usernsSysctl + "=0 lifts the restriction for every program on this host"

// UsernsFix is what to do about UsernsBlocked, a few lines: the profile,
// the weaker sandbox, and (not recommended) the sysctl.
func UsernsFix() string {
	return "allow it to vmchamp's virtiofsd only, with an AppArmor profile (once; sudo asks for your password):\n" +
		"  " + ui.Cyan(appArmorHint()) + "\n" +
		"or, without root, a weaker sandbox for virtiofsd (Landlock and seccomp, no namespaces):\n" +
		"  " + ui.Cyan(ConfineCommand) + "\n" +
		sysctlNote
}

// UsernsFixLine is UsernsFix in one line, for status.
func UsernsFixLine() string {
	return "allow it to vmchamp's virtiofsd only, with an AppArmor profile (once, with sudo): " + appArmorHint() +
		"; or, without root, a weaker sandbox for virtiofsd (Landlock and seccomp, no namespaces): " + ConfineCommand +
		"; " + sysctlNote
}

func indentLines(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// AppArmorProfile is the AppArmor profile that lets the virtiofsd of vm
// machines make the user namespace of its sandbox (unconfined
// otherwise), for that binary only: every version of the embedded one
// (<cache>/vmassets/<version>/virtiofsd, the cache dir's real path),
// else the binary VMCHAMP_VIRTIOFSD names (its real path).
func AppArmorProfile() (string, error) {
	base, err := vmAssetsBase()
	if err != nil {
		return "", err
	}
	return appArmorProfileFor(lookVMTools().virtiofsd, base)
}

// appArmorProfileFor is AppArmorProfile for the virtiofsd binary bin and
// the dir of the embedded bundles, base.
func appArmorProfileFor(bin, base string) (string, error) {
	if bin == "" {
		return "", errors.New("no virtiofsd: nothing to write a profile for")
	}
	var path string
	if strings.HasPrefix(bin, base+"/") {
		real, err := realPath(base)
		if err != nil {
			return "", err
		}
		if path, err = appArmorPath(real, "/*/virtiofsd"); err != nil {
			return "", err
		}
	} else {
		real, err := filepath.EvalSymlinks(bin)
		if err != nil {
			return "", err
		}
		if path, err = appArmorPath(real, ""); err != nil {
			return "", err
		}
	}
	return appArmorProfileText(path), nil
}

// appArmorProfileText is the profile for the path (a glob) of virtiofsd.
func appArmorProfileText(path string) string {
	return "# Lets vmchamp's virtiofsd make the user namespace of its sandbox,\n" +
		"# nothing else changes for it. Written by vmchamp.\n" +
		"abi <abi/4.0>,\n" +
		"include <tunables/global>\n" +
		"profile " + AppArmorProfileName + " \"" + path + "\" flags=(unconfined) {\n" +
		"  userns,\n" +
		"}\n"
}

// plainPathRe is a path the profile takes as is in double quotes: no
// glob, variable, quote or escape characters of AppArmor.
var plainPathRe = regexp.MustCompile(`^/[A-Za-z0-9._/+~=:@, -]*$`)

// appArmorPath is the profile's path for the real path real and the glob
// suffix, or why real cannot be in a profile.
func appArmorPath(real, suffix string) (string, error) {
	if !plainPathRe.MatchString(real) {
		return "", fmt.Errorf("the path %s has characters an AppArmor profile would take for a pattern: set VMCHAMP_DIR (or XDG_CACHE_HOME) to a plainer path", real)
	}
	return real + suffix, nil
}

// realPath is path with every symlink resolved: what AppArmor matches
// (the binary's path as the kernel sees it). A path not there yet is
// resolved as far as it is.
func realPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s: not absolute", path)
	}
	rest := ""
	p := path
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path, nil
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}
