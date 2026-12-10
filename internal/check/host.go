package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Host checks the host itself: architecture, CPUs and memory, /dev/kvm,
// nested virtualization, the kernel and what the vm backend needs.
func Host(e *Env) Section {
	s := Section{Title: "host"}
	s.Items = append(s.Items, Item{Status: OK, Label: "os", Brief: runtime.GOOS + "/" + runtime.GOARCH})
	s.Items = append(s.Items, Item{Status: Info, Label: "cpus", Brief: strconv.Itoa(runtime.NumCPU()) + " cpus"})
	s.Items = append(s.Items, memItem(runcfg.HostMemory()))
	kvm := statKVM("/dev/kvm")
	kvm.container = inContainer("/")
	s.Items = append(s.Items, kvmItem(kvm))
	s.Items = append(s.Items, nestedItem(readNested("/sys/module")))
	s.Items = append(s.Items, kernelItem(kernelRelease()), landlockItem(engine.LandlockABI()))
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	s.Items = append(s.Items, systemFileItems(readFile, name)...)
	// For a vm project, as Info without a project (vm is the default),
	// else only verbose: qemu -version takes time.
	if vm := e != nil && e.Backend == engine.BackendVM; vm || e == nil || e.Backend == "" || e.Verbose {
		s.Items = append(s.Items, vmItems(engine.DetectVMHost(), vm)...)
		s.Items = append(s.Items, sandboxItem(engine.VirtiofsdSandbox, engine.CheckUserns(ctxOf(e), false), engine.HasLandlock(), vm))
	}
	return s
}

// sandboxItem is how the virtiofsd of vm machines is sandboxed: mode is
// virtiofsd_sandbox, c whether its namespace sandbox works here (on a
// host whose AppArmor restricts user namespaces: a probe, or the loaded
// profiles before the first start), landlock whether the kernel has
// Landlock. Unless the project is on vm (vm false) it is Info.
func sandboxItem(mode string, c engine.UsernsCheck, landlock, vm bool) Item {
	it := Item{Status: OK, Label: "virtiofsd sandbox", Brief: "namespace sandbox"}
	unset := "vmchamp self config --unset virtiofsd_sandbox"
	switch {
	case mode == config.VirtiofsdConfine && !landlock:
		it = Item{Status: Fail, Label: it.Label, Detail: "virtiofsd_sandbox=confine, but this kernel has no Landlock: vm machines do not start",
			Hint: unset + " · back to the namespace sandbox"}
	case mode == config.VirtiofsdConfine:
		it = Item{Status: Warn, Label: it.Label, Brief: "confine, the weaker one",
			Detail: "the weaker one, as vmchamp self config's virtiofsd_sandbox=confine says: Landlock and seccomp, no namespaces"}
		switch c.State {
		case engine.UsernsBlocked, engine.UsernsUnknown:
			it.Detail += ", as AppArmor refuses virtiofsd a user namespace here"
			if engine.AppArmorProfileCopied() {
				it.Hint = "the namespace sandbox with an AppArmor profile (once, with sudo): " + engine.AppArmorInstallLine() + "; then " + unset
			} else {
				// Under confine start writes no profile: back first.
				it.Hint = "the namespace sandbox with an AppArmor profile: " + unset + "; then " + engine.AppArmorStartWrites
			}
		case engine.UsernsAllowed:
			it.Detail += "; AppArmor lets virtiofsd make the namespace sandbox here (its profile is installed)"
			it.Hint = unset
		default:
			it.Detail += "; this host does not restrict user namespaces"
			it.Hint = unset
		}
	case c.State == engine.UsernsAllowed:
		it.Brief = "namespace sandbox · AppArmor profile"
	case c.State == engine.UsernsBlocked:
		it = Item{Status: Fail, Label: it.Label, Detail: "vm machines cannot start: " + engine.UsernsProblem(c), Hint: engine.UsernsFixLine()}
	case c.State == engine.UsernsUnknown:
		it = Item{Status: Warn, Label: it.Label, Detail: engine.UsernsProblem(c) + "; the first start of a vm machine tells", Hint: engine.UsernsFixLine()}
	}
	if !vm {
		it.Status = Info
	}
	return it
}

// runningVMs counts the vm machines that run; a var for tests.
var runningVMs = func() int {
	ms, _ := engine.VMMachines(context.Background())
	n := 0
	for _, m := range ms {
		if m.Running() {
			n++
		}
	}
	return n
}

// toolsErrHint is the hint for a broken copy of the embedded tools in
// the cache (vmassets), with running vm machines: those run their
// helpers from it, so self repair only checks it then.
func toolsErrHint(running int) string {
	const env = "or set VMCHAMP_QEMU and VMCHAMP_VIRTIOFSD"
	if running == 0 {
		return "vmchamp self repair · extracts them anew, " + env
	}
	verb := " run"
	if running == 1 {
		verb = " runs"
	}
	return plural(running, "vm machine") + verb + " from them: stop the machines (vmchamp stop), then vmchamp self repair extracts them anew, " + env
}

// vmItems are what the vm backend needs of the host, h: qemu, virtiofsd,
// vhost-device-vsock, ping_group_range and a static vmchamp. Unless the project
// is on vm (vm false) they are Info: only status --verbose shows them.
func vmItems(h engine.VMHost, vm bool) []Item {
	const noBundle = "missing: this vmchamp has none built in"
	const bundleHint = "use a vmchamp release or one from build.sh, which embeds QEMU and virtiofsd"
	brief := strings.TrimSpace("qemu " + h.QEMUVersion)
	if h.Source != engine.SourceEmbedded {
		brief += " (" + h.Source + ")" // a developer's, VMCHAMP_QEMU
	}
	qemu := Item{Status: OK, Label: "qemu", Brief: brief}
	switch {
	case h.ToolsErr != nil:
		qemu = Item{Status: Warn, Label: "qemu", Detail: h.ToolsErr.Error(), Hint: toolsErrHint(runningVMs())}
	case h.QEMU == "":
		qemu = Item{Status: Warn, Label: "qemu", Detail: noBundle, Hint: bundleHint}
	}
	virtiofsd := Item{Status: OK, Label: "virtiofsd", Brief: strings.TrimSpace("virtiofsd " + h.VirtiofsdVersion)}
	if h.Virtiofsd == "" {
		virtiofsd = Item{Status: Warn, Label: "virtiofsd", Detail: noBundle, Hint: bundleHint}
	}
	vsock := Item{Status: OK, Label: engine.VsockdName, Brief: strings.TrimSpace(engine.VsockdName + " " + h.VsockdVersion)}
	if h.VsockdSource != h.Source {
		vsock.Brief += ", " + h.VsockdSource
	}
	if !h.Vsock {
		vsock = Item{Status: Warn, Label: engine.VsockdName, Detail: "missing: network closed needs it (vm backend)",
			Hint: "use a vmchamp from build.sh, which embeds it (patched: docs/dev/qemu-static.md), or set VMCHAMP_VSOCKD"}
	}
	ping := Item{Status: OK, Label: "ping_group_range"}
	if !h.Ping {
		// Not a warning: stock Ubuntu says "1 0"; only status --verbose
		// shows it, as a hint, with the sysctl.
		ping = Item{Status: Info, Label: "ping_group_range", Detail: "does not cover your groups: ping (ICMP) in machines gets EACCES, an admin-prohibited reply",
			Hint: "sudo sysctl net.ipv4.ping_group_range='0 2147483647' · for good the same in /etc/sysctl.d/ (systemd 243 or newer sets it)"}
	}
	static := Item{Status: OK, Label: "vmchamp binary"}
	if !h.Static {
		static = Item{Status: Warn, Label: "vmchamp binary", Detail: "not static: the vm backend cannot run it in machines",
			Hint: "build it with CGO_ENABLED=0 (build.sh does)"}
	}
	items := []Item{qemu, virtiofsd, vsock, ping, static}
	if h.Source != "" {
		// Where qemu and virtiofsd come from: embedded, the host's.
		items = append(items, Item{Status: OK, Label: "vm tools", Brief: h.Source})
	}
	if !vm {
		for i := range items {
			items[i].Status = Info
		}
	}
	return items
}

func memItem(n int64) Item {
	if n <= 0 {
		return Item{Status: Info, Label: "memory"}
	}
	return Item{Status: Info, Label: "memory", Brief: ui.Bytes(n)}
}

// kvmState is what kvmItem needs to know about /dev/kvm.
type kvmState struct {
	exists, char, access bool
	err                  error  // of stat, other than not existing
	group                string // the group of the device, "" if unknown
	member               bool   // the user is in group (per the group database)
	container            bool   // the host is itself a container (inContainer)
}

// inContainer tells whether the root root is that of a container, by the
// files Docker and Podman put there (as systemd-detect-virt does): a
// Docker-in-Docker host such as a Google Cloud Workstation.
func inContainer(root string) bool {
	for _, f := range []string{".dockerenv", "run/.containerenv"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			return true
		}
	}
	return false
}

func statKVM(path string) kvmState {
	var st kvmState
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st
	} else if err != nil {
		st.err = err
		return st
	}
	st.exists = true
	st.char = fi.Mode()&fs.ModeCharDevice != 0
	st.access = unix.Access(path, unix.R_OK|unix.W_OK) == nil
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		gid := strconv.FormatUint(uint64(sys.Gid), 10)
		if g, err := user.LookupGroupId(gid); err == nil {
			st.group = g.Name
		}
		if u, err := user.Current(); err == nil {
			if ids, err := u.GroupIds(); err == nil {
				for _, id := range ids {
					st.member = st.member || id == gid
				}
			}
		}
	}
	return st
}

// kvmItem: the vm backend needs /dev/kvm, read- and writable for the user. Without
// it machines can still be containers (the container backend): a warning.
func kvmItem(st kvmState) (it Item) {
	it = Item{Status: Warn, Label: "/dev/kvm"}
	defer func() {
		if it.Status != OK {
			sep := "; "
			if ui.IsCommand(it.Hint) && !strings.Contains(it.Hint, " · ") {
				sep = " · "
			}
			it.Hint = strings.TrimPrefix(it.Hint+sep+"until then machines can only be containers (setup's backend container)", sep)
		}
	}()
	group := st.group
	if group == "" {
		group = "kvm"
	}
	switch {
	case st.err != nil:
		it.Detail = st.err.Error()
	case !st.exists && st.container:
		it.Detail = "missing in this container"
		it.Hint = "this host is itself a container: its engine has to pass /dev/kvm in (docker run --device /dev/kvm), with VT-x/AMD-V (or nested virtualization) on the machine below"
	case !st.exists:
		it.Detail = "missing"
		it.Hint = "turn on VT-x/AMD-V in the firmware, then sudo modprobe kvm_intel (or kvm_amd)"
	case !st.char:
		it.Detail = "not a device"
	case st.access:
		return Item{Status: OK, Label: "/dev/kvm", Brief: "kvm"}
	case st.member:
		it.Detail = "not writable in this session"
		it.Hint = "log out and in again (you are in group " + group + " already)"
	default:
		it.Detail = "not writable for you"
		it.Hint = "sudo usermod -aG " + group + " $USER · then log in again"
	}
	return it
}

// readNested reads the nested parameter of kvm_intel and kvm_amd under
// dir (/sys/module): module name to its value.
func readNested(dir string) map[string]string {
	m := map[string]string{}
	for _, mod := range []string{"kvm_intel", "kvm_amd"} {
		if b, err := os.ReadFile(dir + "/" + mod + "/parameters/nested"); err == nil {
			m[mod] = strings.TrimSpace(string(b))
		}
	}
	return m
}

// nestedItem tells whether machines can run VMs themselves (setup's
// nested). It is optional: Info either way.
func nestedItem(nested map[string]string) Item {
	it := Item{Status: Info, Label: "nested virt"}
	for _, mod := range []string{"kvm_intel", "kvm_amd"} {
		v, ok := nested[mod]
		if !ok {
			continue
		}
		if v == "Y" || v == "1" {
			it.Brief = "nested"
			return it
		}
		it.Detail = "off (" + mod + ")"
		it.Hint = "for VMs in machines (setup's nested): options " + mod + " nested=1 in /etc/modprobe.d/kvm.conf, then reload " + mod
		return it
	}
	return it
}

// kernelRelease is uname's release of this kernel, "" if unknown.
func kernelRelease() string {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return ""
	}
	return unix.ByteSliceToString(u.Release[:])
}

// MinKernel is the oldest Linux vmchamp takes: Ubuntu 22.04's, the
// oldest LTS host it is meant for.
const MinKernel = "5.15"

// kernelNeeds are the kernel features vmchamp uses, the release that
// brought each, and what fails without it.
var kernelNeeds = []struct {
	major, minor int
	fails        string
}{
	{5, 3, "pidfd (5.3): vm machines' QEMU, virtiofsd and helpers are not tracked"},
	{5, 6, "openat2 (5.6): shared dirs cannot be opened without following symlinks, start refuses"},
	{5, 12, "mount_setattr (5.12): limits of container machines on rootless Podman"},
	{5, 13, "Landlock (5.13): vhost-device-vsock runs without a file limit, virtiofsd_sandbox=confine is refused"},
}

// kernelItem is the kernel release r: a Fail below MinKernel, with what
// fails there.
func kernelItem(r string) Item {
	if r == "" {
		return Item{Status: Info, Label: "kernel"}
	}
	it := Item{Status: Info, Label: "kernel", Brief: "kernel " + r}
	var major, minor int
	if n, _ := fmt.Sscanf(r, "%d.%d", &major, &minor); n != 2 || major > 5 || major == 5 && minor >= 15 {
		return it
	}
	var fails []string
	for _, k := range kernelNeeds {
		if major < k.major || major == k.major && minor < k.minor {
			fails = append(fails, k.fails)
		}
	}
	it.Status = Fail
	it.Detail = "kernel " + r + ": vmchamp needs Linux " + MinKernel + " or newer"
	if len(fails) > 0 {
		it.Detail += "; here it lacks " + strings.Join(fails, "; ")
	} else {
		it.Detail += "; it is not tested below it"
	}
	it.Hint = "update the kernel (" + MinKernel + " or newer)"
	return it
}

// landlockLacks is what Landlock below each ABI leaves out of
// vmchamp internal confine (vhost-device-vsock, virtiofsd_sandbox=confine).
var landlockLacks = []string{
	2: "renames and links across dirs are refused",
	3: "truncate is not limited",
	4: "TCP bind and connect are not limited",
	5: "ioctl on devices is not limited",
	6: "abstract unix sockets and signals are not limited",
}

// landlockItem is this kernel's Landlock ABI abi (0: none) and what
// confine lacks below the newest it uses.
func landlockItem(abi int) Item {
	it := Item{Status: Info, Label: "landlock"}
	if abi <= 0 {
		it.Brief = "no Landlock"
		it.Detail = "no Landlock in this kernel (5.13 or newer, in lsm=): vhost-device-vsock runs without a file limit, virtiofsd_sandbox=confine is refused"
		return it
	}
	it.Brief = "Landlock ABI " + strconv.Itoa(abi)
	var lacks []string
	for v := abi + 1; v < len(landlockLacks); v++ {
		lacks = append(lacks, landlockLacks[v]+" (ABI "+strconv.Itoa(v)+")")
	}
	if len(lacks) > 0 {
		it.Detail = "Landlock ABI " + strconv.Itoa(abi) + ": in confine " + strings.Join(lacks, ", ")
	}
	return it
}

// ctxOf is e's context, for an Env without one (tests) the background.
func ctxOf(e *Env) context.Context {
	if e == nil || e.Ctx == nil {
		return context.Background()
	}
	return e.Ctx
}
