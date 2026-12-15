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

// VirtiofsdSandbox is virtiofsd's sandbox: its own namespace sandbox
// (config.VirtiofsdNamespace) or vmchamp internal confine without
// namespaces (config.VirtiofsdConfine). main sets it from the config.
var VirtiofsdSandbox = config.VirtiofsdNamespace

// confined reports whether virtiofsd runs under vmchamp internal confine.
func confined() bool { return VirtiofsdSandbox == config.VirtiofsdConfine }

// AppArmor's restriction of unprivileged user namespaces (Ubuntu 23.10+):
// an unconfined program's new user namespace lands in the profile
// unprivileged_userns, without capabilities or mounts.
const (
	usernsSysctl = "kernel.apparmor_restrict_unprivileged_userns"
	// The profile vmchamp offers, and where AppArmorInstallLine puts it.
	AppArmorProfileName = "vmchamp-virtiofsd"
	AppArmorProfileFile = "/etc/apparmor.d/" + AppArmorProfileName
)

// Userns is what CheckUserns found about virtiofsd's namespace sandbox.
type Userns int

const (
	// UsernsFree: the host does not restrict user namespaces.
	UsernsFree Userns = iota
	// UsernsAllowed: it does, but virtiofsd may (probed, or the AppArmor
	// profile is loaded).
	UsernsAllowed
	// UsernsBlocked: it does, and virtiofsd may not.
	UsernsBlocked
	// UsernsUnknown: it does; no virtiofsd to probe yet and the loaded
	// profiles are unreadable.
	UsernsUnknown
)

// UsernsCheck is CheckUserns' result.
type UsernsCheck struct {
	State Userns
	// Probe is the failed probe's last words (UsernsBlocked); "" if none.
	Probe string
}

// usernsHost is usernsVerdict's input; faked in tests.
type usernsHost struct {
	// restricted reports whether the sysctl is on.
	restricted func() bool
	// virtiofsd is the binary to probe; "" if none yet.
	virtiofsd string
	// probe briefly runs virtiofsd's namespace sandbox; nil if it works.
	probe func(bin string) error
	// profileLoaded reports whether AppArmorProfileName is loaded; ok is
	// false if unknown.
	profileLoaded func() (loaded, ok bool)
}

// usernsVerdict probes only under the restriction; without a virtiofsd
// it falls back to the loaded profiles.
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

// CheckUserns reports whether virtiofsd's namespace sandbox works here.
// With extract (start, setup) the embedded tools are extracted first so
// the probe can run; status probes only if they already are.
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

// VirtiofsdReady is start's and setup's early check that virtiofsd can
// run with virtiofsd_sandbox's sandbox; the error says what to do.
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

// UsernsProblem describes a UsernsBlocked or UsernsUnknown c in one line.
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

// AppArmorInstallLine is the shell line installing the profile
// WriteAppArmorProfile wrote.
func AppArmorInstallLine() string {
	p, err := appArmorCopyPath()
	if err != nil {
		p = AppArmorProfileName + ".apparmor"
	}
	return "sudo cp " + shellPath(p) + " " + AppArmorProfileFile + " && sudo apparmor_parser -r " + AppArmorProfileFile
}

// shellPath is p for a shell line: ~/ for the home, quoted if needed.
func shellPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") && plainShellRe.MatchString(p[len(home):]) {
		return "~" + p[len(home):]
	}
	if plainShellRe.MatchString(p) {
		return p
	}
	return shq.Quote(p)
}

// plainShellRe matches a path that needs no shell quoting.
var plainShellRe = regexp.MustCompile(`^[A-Za-z0-9._/+=:@,-]+$`)

// appArmorCopyPath is where the profile is written for the user to install.
func appArmorCopyPath() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, AppArmorProfileName+".apparmor"), nil
}

// WriteAppArmorProfile writes AppArmorProfile for AppArmorInstallLine.
// Best effort: without virtiofsd the install line fails on the missing file.
func WriteAppArmorProfile() {
	s, err := AppArmorProfile()
	if err != nil {
		return
	}
	if p, err := appArmorCopyPath(); err == nil {
		os.WriteFile(p, []byte(s), 0o644)
	}
}

// AppArmorProfileCopied tells whether the cache holds the profile as
// AppArmorProfile makes it now, for AppArmorInstallLine. Read-only, for
// status.
func AppArmorProfileCopied() bool {
	s, err := AppArmorProfile()
	if err != nil {
		return false
	}
	p, err := appArmorCopyPath()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && string(b) == s
}

// AppArmorStartWrites says what writes the profile to the cache: start
// does where the namespace sandbox is refused (VirtiofsdReady).
const AppArmorStartWrites = "the next vmchamp start of a vm machine writes it to the cache and shows the sudo line that installs it"

// appArmorHint writes the profile and returns the line that installs it.
func appArmorHint() string {
	WriteAppArmorProfile()
	return AppArmorInstallLine()
}

// appArmorStatusHint is appArmorHint for status, which writes nothing:
// the line if the cache holds the profile, else what writes it.
func appArmorStatusHint() string {
	if AppArmorProfileCopied() {
		return AppArmorInstallLine()
	}
	return "its copy is missing or outdated, " + AppArmorStartWrites
}

// ConfineCommand sets the weaker sandbox.
var ConfineCommand = "vmchamp self config virtiofsd_sandbox=" + config.VirtiofsdConfine

// sysctlNote offers the sysctl, not recommended.
const sysctlNote = "not recommended: sudo sysctl " + usernsSysctl + "=0 lifts the restriction for every program on this host"

// UsernsFix lists the fixes for UsernsBlocked: the profile, the weaker
// sandbox, and (not recommended) the sysctl.
func UsernsFix() string {
	return "allow it to the vmchamp virtiofsd only, with an AppArmor profile (once; sudo asks for your password):\n" +
		"  " + ui.Cyan(appArmorHint()) + "\n" +
		"or, without root, a weaker sandbox for virtiofsd (Landlock and seccomp, no namespaces):\n" +
		"  " + ui.Cyan(ConfineCommand) + "\n" +
		sysctlNote
}

// UsernsFixLine is UsernsFix in one line, for status: it writes nothing.
func UsernsFixLine() string {
	return "allow it to the vmchamp virtiofsd only, with an AppArmor profile (once, with sudo): " + appArmorStatusHint() +
		"; or, without root, a weaker sandbox for virtiofsd (Landlock and seccomp, no namespaces): " + ConfineCommand +
		"; " + sysctlNote
}

func indentLines(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// AppArmorProfile lets only vmchamp's virtiofsd create its sandbox's user
// namespace (otherwise unconfined): every version of the embedded binary
// (<cache>/vmassets/*/virtiofsd, real path), else VMCHAMP_VIRTIOFSD's.
func AppArmorProfile() (string, error) {
	base, err := vmAssetsBase()
	if err != nil {
		return "", err
	}
	return appArmorProfileFor(lookVMTools().virtiofsd, base)
}

// appArmorProfileFor is AppArmorProfile for bin, with base the dir of the
// embedded bundles.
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

// appArmorProfileText is the profile for virtiofsd's path glob.
func appArmorProfileText(path string) string {
	return "# Lets vmchamp's virtiofsd make the user namespace of its sandbox,\n" +
		"# nothing else changes for it. Written by vmchamp.\n" +
		"abi <abi/4.0>,\n" +
		"include <tunables/global>\n" +
		"profile " + AppArmorProfileName + " \"" + path + "\" flags=(unconfined) {\n" +
		"  userns,\n" +
		"}\n"
}

// plainPathRe matches a path free of AppArmor glob, variable, quote and
// escape characters.
var plainPathRe = regexp.MustCompile(`^/[A-Za-z0-9._/+~=:@, -]*$`)

// appArmorPath is real plus the glob suffix, or why real cannot go into
// a profile.
func appArmorPath(real, suffix string) (string, error) {
	if !plainPathRe.MatchString(real) {
		return "", fmt.Errorf("the path %s has characters an AppArmor profile would take for a pattern: set VMCHAMP_DIR (or XDG_CACHE_HOME) to a plainer path", real)
	}
	return real + suffix, nil
}

// realPath resolves symlinks as far as path exists, since AppArmor matches
// the path the kernel sees.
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
