package engine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/config"
)

// The probe of a real virtiofsd: its namespace sandbox works on a host
// without the restriction (this one, unless it restricts).
func TestProbeVirtiofsd(t *testing.T) {
	bin := testVirtiofsd()
	if bin == "" {
		t.Skip("no virtiofsd (VMCHAMP_TEST_VIRTIOFSD)")
	}
	if usernsRestricted() {
		t.Skip("this host restricts user namespaces")
	}
	if err := probeVirtiofsdNow(context.Background(), bin); err != nil {
		t.Fatalf("probe: %v", err)
	}
	// Nothing of it is left: no child of ours runs it.
	for _, c := range procChildren(os.Getpid()) {
		if exeIs(c, []string{"virtiofsd"}) {
			t.Errorf("virtiofsd %d still runs", c)
		}
	}
}

// A probe cut short by its ctx is not kept: the next one, of the same
// binary, runs and is kept.
func TestProbeVirtiofsdCancelled(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "virtiofsd")
	os.WriteFile(bin, []byte("#!/bin/sh\nsleep 0.3\necho ended >&2\nexit 1\n"), 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := probeVirtiofsd(ctx, bin); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("cancelled: %v", err)
	}
	if err := probeVirtiofsd(context.Background(), bin); err == nil || err.Error() != "ended" {
		t.Errorf("after a cancelled probe: %v", err)
	}
	os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if err := probeVirtiofsd(context.Background(), bin); err == nil || err.Error() != "ended" {
		t.Errorf("not kept: %v", err)
	}
}

// fakeVirtiofsd is a script that says what a virtiofsd under AppArmor's
// restriction says, and ends.
func fakeVirtiofsd(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "virtiofsd")
	script := "#!/bin/sh\necho '[2026-12-05T17:00:00Z ERROR virtiofsd] Error entering sandbox: CleanMount(MountSlave(Os { code: 13, kind: PermissionDenied, message: \"Permission denied\" }))' >&2\nexit 1\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// Where AppArmor restricts user namespaces, start refuses with virtiofsd's words, the
// one-liner, the weaker sandbox and the sysctl; virtiofsd_sandbox=confine passes.
func TestVirtiofsdReadyBlocked(t *testing.T) {
	sysctl := filepath.Join(t.TempDir(), "restrict")
	os.WriteFile(sysctl, []byte("1\n"), 0o644)
	old := usernsSysctlFile
	usernsSysctlFile = sysctl
	t.Cleanup(func() { usernsSysctlFile = old })
	t.Setenv("VMCHAMP_QEMU", "/bin/true")
	t.Setenv("VMCHAMP_VIRTIOFSD", fakeVirtiofsd(t))
	// The refusal writes the profile into the cache, this test's own.
	root := t.TempDir()
	t.Setenv("VMCHAMP_DIR", root)
	os.MkdirAll(filepath.Join(root, "cache"), 0o700)
	err := VirtiofsdReady(context.Background())
	if err == nil {
		t.Fatal("not refused")
	}
	if _, err := os.Stat(filepath.Join(root, "cache", AppArmorProfileName+".apparmor")); err != nil {
		t.Errorf("profile not in the test's cache: %v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"vm machines cannot start here: AppArmor refuses virtiofsd (it serves /work and the home) the user namespace of its sandbox (kernel.apparmor_restrict_unprivileged_userns=1, the default since Ubuntu 23.10) (virtiofsd: Error entering sandbox: CleanMount(MountSlave(",
		AppArmorInstallLine(),
		"vmchamp self config virtiofsd_sandbox=confine",
		"not recommended: sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("no %q in:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "[2026") {
		t.Errorf("virtiofsd's log prefix: %s", msg)
	}
	if c := CheckUserns(context.Background(), false); c.State != UsernsBlocked {
		t.Errorf("status: %+v", c)
	}

	VirtiofsdSandbox = config.VirtiofsdConfine
	t.Cleanup(func() { VirtiofsdSandbox = config.VirtiofsdNamespace })
	if err := VirtiofsdReady(context.Background()); HasLandlock() && err != nil {
		t.Errorf("confine: %v", err)
	} else if !HasLandlock() && (err == nil || !strings.Contains(err.Error(), "needs Landlock")) {
		t.Errorf("confine without Landlock: %v", err)
	}

	// Without the restriction nothing is probed (the fake would fail).
	os.WriteFile(sysctl, []byte("0\n"), 0o644)
	VirtiofsdSandbox = config.VirtiofsdNamespace
	if err := VirtiofsdReady(context.Background()); err != nil {
		t.Errorf("unrestricted: %v", err)
	}
}

// The loaded profiles, as AppArmor lists them.
func TestAppArmorProfileLoaded(t *testing.T) {
	dir := t.TempDir()
	old := appArmorProfilesDir
	appArmorProfilesDir = dir
	t.Cleanup(func() { appArmorProfilesDir = old })
	if loaded, ok := appArmorProfileLoaded(); loaded || !ok {
		t.Errorf("none: %v %v", loaded, ok)
	}
	for i, n := range []string{"docker-default", "passt"} {
		os.MkdirAll(filepath.Join(dir, strconv.Itoa(i)), 0o755)
		os.WriteFile(filepath.Join(dir, strconv.Itoa(i), "name"), []byte(n+"\n"), 0o644)
	}
	if loaded, ok := appArmorProfileLoaded(); loaded || !ok {
		t.Errorf("others: %v %v", loaded, ok)
	}
	os.MkdirAll(filepath.Join(dir, "9"), 0o755)
	os.WriteFile(filepath.Join(dir, "9", "name"), []byte(AppArmorProfileName+"\n"), 0o644)
	if loaded, ok := appArmorProfileLoaded(); !loaded || !ok {
		t.Errorf("ours: %v %v", loaded, ok)
	}
	appArmorProfilesDir = filepath.Join(dir, "gone")
	if _, ok := appArmorProfileLoaded(); ok {
		t.Error("no list: ok")
	}
}

// confineCLI is a `vmchamp` that serves only confine: this test binary
// (TestConfineHelper's "cli").
func confineCLI(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "vmchamp")
	script := "#!/bin/sh\nVMCHAMP_CONFINE_TEST=cli exec '" + os.Args[0] + "' '-test.run=^TestConfineHelper$' -- \"$@\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// virtiofsd_sandbox=confine: a real virtiofsd starts under confine, on
// the fds vmchamp opened (the pinned dir), and waits for QEMU.
func TestStartVirtiofsdConfined(t *testing.T) {
	needLandlock(t)
	bin := testVirtiofsd()
	if bin == "" {
		t.Skip("no virtiofsd (VMCHAMP_TEST_VIRTIOFSD)")
	}
	t.Setenv("VMCHAMP_VIRTIOFSD", bin)
	t.Setenv("VMCHAMP_QEMU", "/bin/true")
	cli := confineCLI(t)
	oldExe := confineExe
	confineExe = func() (string, error) { return cli, nil }
	VirtiofsdSandbox = config.VirtiofsdConfine
	t.Cleanup(func() { confineExe = oldExe; VirtiofsdSandbox = config.VirtiofsdNamespace })
	run := sockDir(t)
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	proj := filepath.Join(tmp, "src", "proj")
	os.MkdirAll(proj, 0o755)
	sh := VMShare{Tag: "vol0", Dir: proj, Pin: true}
	socket := filepath.Join(run, "fs.sock")
	if err := startVirtiofsd(context.Background(), run, sh, socket); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { killHelpers(run, "virtiofsd") })
	pid, ok := helperPid(filepath.Join(run, "virtiofsd-vol0.pid"))
	if !ok || !exeIs(pid, []string{"virtiofsd"}) {
		t.Fatalf("no virtiofsd: %d %v", pid, ok)
	}
	// It serves the dir vmchamp opened: its fd 4.
	if l, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/fd/4"); err != nil || l != proj {
		t.Errorf("fd 4: %q %v", l, err)
	}
	if !isSocket(socket) {
		t.Error("no socket")
	}
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if !strings.Contains(string(b), "NoNewPrivs:\t1") || !strings.Contains(string(b), "Seccomp:\t2") {
		t.Errorf("not confined:\n%s", b)
	}
	killHelpers(run, "virtiofsd")

	// A part swapped for a link since the machine was made: refused
	// before virtiofsd starts, as in the namespace sandbox.
	os.Rename(filepath.Join(tmp, "src"), filepath.Join(tmp, "src.old"))
	os.MkdirAll(filepath.Join(tmp, "secret", "proj"), 0o755)
	os.Symlink(filepath.Join(tmp, "secret"), filepath.Join(tmp, "src"))
	if err := startVirtiofsd(context.Background(), run, sh, socket); err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("swapped: %v", err)
	}
}
