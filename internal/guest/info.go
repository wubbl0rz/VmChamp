package guest

// vmchamp internal guest info: what vmchamp-info (plan's InfoCommand) prints, for
// a person or an AI agent in the machine. Unlike the other tools it runs
// as whoever asks, in a vm machine and in a container, and only reads.

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
	"golang.org/x/sys/unix"
)

// InfoFile is plan's InfoFile: what Setup recorded of the machine at
// the last start, key=value lines (InfoName, ...).
const InfoFile = "/etc/vmchamp/machine"

// CustomFile is the project's custom setup in the machine (plan writes
// it at each start; none: it has none), CustomStateFile how its
// run_user's last run went: "HASH done" or "HASH failed".
const (
	CustomFile      = "/etc/vmchamp/custom.sh"
	CustomStateFile = "/var/lib/vmchamp/custom-user.state"
)

// The keys of InfoFile.
const (
	InfoName      = "name"       // the machine's name on the host (ssh <name>)
	InfoUser      = "user"       // the login user
	InfoKind      = "kind"       // KindVM or KindContainer: what Requires.Kind names
	InfoKernel    = "kernel"     // InfoKernelOwn (a vm's) or InfoKernelHost (a container's)
	InfoNetwork   = "network"    // the network mode: all, internet, filtered, closed
	InfoHostAlias = "host_alias" // network all: where the host's 127.0.0.1 is; "": none
	InfoSudo      = "sudo"       // yes: the user has sudo; no: no root at all (setting sudo)
	InfoNested    = "nested"     // where it can be (a vm's): yes, it runs VMs itself (setting nested; the user in group kvm); no
	InfoUserNS    = "userns"     // where it is asked (a container's): yes, it allows new user namespaces (a feature needs them)
	InfoLinux     = "linux"      // the Linux by its settings name (debian-oldstable): what Requires.Linux names
	InfoTheme     = "theme"      // vmchamp's config key theme: dark or light; "": auto (ThemeFile, what start found)

	// A timed switch (vmchamp network --for): network is in force until
	// network_until (Unix seconds), then network_after; "": none.
	InfoNetworkUntil = "network_until"
	InfoNetworkAfter = "network_after"
)

// What Info.KVM says of /dev/kvm in a vm with nested.
const (
	KVMUsable    = "usable"     // read and write for whoever asks
	KVMNextLogin = "next login" // the user is in group kvm, this login not yet
	KVMDenied    = "denied"     // neither
	KVMMissing   = "missing"    // no /dev/kvm: the host's nested virtualization is off
)

// NoSudo tells whether Setup recorded the machine as one without sudo
// (setting sudo no): the user has no way to root.
func NoSudo() bool { return readKV(path(InfoFile))[InfoSudo] == "no" }

// ThemeFile is plan's ThemeFile: the theme vmchamp start found last on
// the host, dark or light.
const ThemeFile = "/var/lib/vmchamp/theme"

// Theme is the theme for ui.SetTheme, as the prompt decides it: the one
// Setup recorded (vmchamp's config key theme), else ui.ThemeEnv (the
// session vmchamp start opened), else ThemeFile, else dark. Never auto:
// the machine never asks the terminal (its answer could eat keys typed
// meanwhile, or land in the output).
func Theme() string {
	theme := func(t string) bool { return t == ui.ThemeDark || t == ui.ThemeLight }
	if t := readKV(path(InfoFile))[InfoTheme]; theme(t) {
		return t
	}
	if t := os.Getenv(ui.ThemeEnv); theme(t) {
		return t
	}
	if b, err := os.ReadFile(path(ThemeFile)); err == nil {
		if t := strings.TrimSpace(string(b)); theme(t) {
			return t
		}
	}
	return ui.ThemeDark
}

// What InfoFile's kernel says: the machine's own (a vm's: its command
// line, CPUs, memory, disk, clock and hostname are its own) or the
// host's (a container's: those are its host's, its memory its
// cgroup's).
const (
	InfoKernelOwn  = "own"
	InfoKernelHost = "host"
)

// What the guest knows of its kernel command line (plan's Cmdline...).
const (
	cmdlineNet     = "vmchamp.net"
	cmdlineHost    = "vmchamp.host"
	cmdlineReclaim = "vmchamp.reclaim"
)

// infoHelper is a command vmchamp puts on the machine's PATH.
type infoHelper struct{ path, usage, what string }

// infoHelpers are the helpers vmchamp-info mentions, if the machine has
// them (plan's OpenCommand, CopyCommand, ForwardCommand).
var infoHelpers = []infoHelper{
	{"/usr/local/bin/vmchamp-open", "vmchamp-open [path]", "opens path (default .) in the editor on the host"},
	{"/usr/local/bin/vmchamp-copy", "... | vmchamp-copy", "puts its stdin into the host's clipboard"},
	{"/usr/local/bin/vmchamp-forward", "vmchamp-forward [hostport:]port...", "forwards ports of the machine to the host's localhost"},
}

// Info is what vmchamp-info says, its --json as is.
type Info struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`             // KindVM or KindContainer
	Engine  string `json:"engine,omitempty"` // a container's: EngineDocker or EnginePodman; "": a vm, or neither known
	Kernel  string `json:"kernel"`           // own (a vm's), host (a container's): InfoKernelOwn, InfoKernelHost
	Distro  string `json:"distro"`
	Version string `json:"vmchamp_version"` // of the guest binary, which is the host's vmchamp
	Network struct {
		Mode     string `json:"mode"` // all, internet, filtered, closed; "" unknown
		Internet bool   `json:"internet"`
		LAN      bool   `json:"lan"`
		Host     bool   `json:"host"`
		// HostAlias is where network all reaches the host's 127.0.0.1;
		// filtered: rules for host.
		HostAlias string `json:"host_alias,omitempty"`
		// Gateway is the default route's gateway, also DNS (netd's).
		Gateway string `json:"gateway,omitempty"`
		// Rules: network filtered, only what the project's network
		// rules allow (edited on the host).
		Rules bool `json:"rules,omitempty"`
		// Until: a timed switch (vmchamp network --for, on the host):
		// Mode is in force until then (RFC 3339, the machine's local
		// time), then After, by itself.
		Until   string `json:"until,omitempty"`
		After   string `json:"then,omitempty"`
		Summary string `json:"summary"`

		until time.Time
	} `json:"network"`
	// Filter: network filtered, the rules as the host has them (no
	// comments, vmchamp-info filter), Blocked what netd refused lately
	// (--json only); FilterError why neither is known (no bridge).
	Filter      *NetRules   `json:"filter,omitempty"`
	Blocked     *NetBlocked `json:"blocked,omitempty"`
	FilterError string      `json:"filter_error,omitempty"`
	// Mounts are the dirs that are the host's: they survive replacing
	// the machine; the rest of its disk does not.
	Mounts  []InfoMount `json:"mounts"`
	Persist string      `json:"persistence"`
	// Sudo: the user has sudo (no password). Without it there is no way
	// to root in the machine; the host's ssh NAME.root is root.
	Sudo bool `json:"sudo"`
	// Nested: a vm that runs VMs itself (setting nested), the user in
	// group kvm; then KVM says whether /dev/kvm is usable (KVMUsable...).
	Nested bool   `json:"nested,omitempty"`
	KVM    string `json:"kvm,omitempty"`
	// UserNS, a container's: whether it allows new user namespaces
	// (unshare -U), which only features that need them turn on; nil
	// for a vm (its own kernel) or a container Setup did not record.
	UserNS    *bool `json:"userns,omitempty"`
	Resources struct {
		CPUs            int    `json:"cpus"`
		MemTotalMiB     uint64 `json:"memory_total_mib"`
		MemAvailableMiB uint64 `json:"memory_available_mib"`
		// MemLimitMiB is the cgroup's limit, 0 without one.
		MemLimitMiB uint64 `json:"memory_limit_mib,omitempty"`
		// MemUsedMiB is a container's cgroup's memory.current.
		MemUsedMiB   uint64 `json:"memory_used_mib,omitempty"`
		DiskTotalMiB uint64 `json:"disk_total_mib"`
		DiskFreeMiB  uint64 `json:"disk_free_mib"`
		// Balloon: a vm whose freed memory goes back to the host;
		// Reclaimd: vmchamp internal reclaimd gives its idle cache back too.
		Balloon  bool `json:"balloon"`
		Reclaimd bool `json:"reclaimd"`
	} `json:"resources"`
	Helpers []InfoHelper `json:"helpers"`
	// Features are those installed (AppliedFile): the setting features=
	// (vmchamp setup on the host), from the cached layer.
	Features []string `json:"features"`
	// Available are the features not installed that this distro can
	// have, built-in and the user's own (UserFeaturesDir), which are
	// Own too: more via vmchamp setup on the host.
	Available []string `json:"features_available"`
	Own       []string `json:"features_own,omitempty"`
	// Custom is the project's custom setup (CustomFile), "" without
	// one; CustomUser how its run_user's last run went: done, failed,
	// "" not yet (or it has none).
	Custom     string `json:"custom,omitempty"`
	CustomUser string `json:"custom_user,omitempty"`

	distroShort string // the text's: debian 13
}

// InfoMount is a dir of the machine that is the host's, by its path in
// the machine only: where it is on the host would name the host user
// and their dirs (audit VV-5).
type InfoMount struct {
	Guest string `json:"guest"`
}

// InfoMountKey is InfoFile's key of a mount, a line each:
// mount=<guest path>.
const InfoMountKey = "mount"

// InfoHelper is a helper command the machine has.
type InfoHelper struct {
	Command string `json:"command"`
	Usage   string `json:"usage"`
	What    string `json:"what"`
}

// ErrNotMachine is the error outside a vmchamp machine.
var ErrNotMachine = errors.New("not in a vmchamp machine")

// What GatherInfo asks the system, vars for tests: the CPUs, the size
// and free space of a file system, the build of this binary, the
// environment.
var (
	numCPU = runtime.NumCPU
	statFS = func(p string) (total, free uint64, err error) {
		var s unix.Statfs_t
		if err := unix.Statfs(p, &s); err != nil {
			return 0, 0, err
		}
		return s.Blocks * uint64(s.Bsize), s.Bavail * uint64(s.Bsize), nil
	}
	buildInfo = func() *debug.BuildInfo { bi, _ := debug.ReadBuildInfo(); return bi }
)

// GatherInfo finds out what Info says, from the files under Root; it
// fails with ErrNotMachine outside a vmchamp machine.
func GatherInfo() (*Info, error) {
	rec := readKV(path(InfoFile))
	cmdline := parseCmdline(readString("/proc/cmdline"))
	kind, kernel := rec[InfoKind], rec[InfoKernel]
	if kind == "" {
		// A machine Setup has not recorded yet: a vm by its cmdline
		// (not a container's: it would see its host's).
		switch {
		case exists("/run/.containerenv") || exists("/.dockerenv"):
			kind, kernel = KindContainer, InfoKernelHost
		case cmdline[cmdlineNet] != "":
			kind, kernel = KindVM, InfoKernelOwn
		}
	}
	if kind == "" || (!exists(InfoFile) && !exists("/etc/vmchamp/hostname") && !exists("/.vmchamp/vmchamp")) {
		return nil, ErrNotMachine
	}
	if kernel != InfoKernelOwn {
		// Only its own kernel's.
		cmdline = map[string]string{}
		kernel = InfoKernelHost
	}
	in := &Info{Version: guestVersion(buildInfo()), Kernel: kernel}
	in.Kind = KindContainer
	switch {
	case kind == KindVM:
		in.Kind = KindVM
	case exists("/run/.containerenv"):
		in.Engine = EnginePodman
	case exists("/.dockerenv"):
		in.Engine = EngineDocker
	}
	in.Name = rec[InfoName]
	if in.Name == "" {
		in.Name = cmdline[cmdlineHost]
	}
	if in.Name == "" {
		in.Name = strings.TrimSpace(readString("/proc/sys/kernel/hostname"))
	}
	in.Distro, in.distroShort = osRelease(readString("/etc/os-release"))

	// The mode Setup recorded: a running machine's changes in place
	// (between internet, all and filtered); else a vm's boot's.
	mode := rec[InfoNetwork]
	if mode == "" {
		mode = cmdline[cmdlineNet]
	}
	mode, until, after := timedNetwork(mode, rec[InfoNetworkUntil], rec[InfoNetworkAfter], now())
	setNetwork(in, mode, rec[InfoHostAlias], defaultGateway(readString("/proc/net/route")))
	if !until.IsZero() {
		setTimed(in, until, after)
	}

	// The mounts Setup recorded (the machine's paths); a machine it
	// has not recorded them in: /work and the home, if mounted.
	in.Mounts = recordedMounts(readString(InfoFile))
	if len(in.Mounts) == 0 {
		mounts := mountPoints(readString("/proc/self/mountinfo"))
		for _, d := range []string{"/work", homeOf(rec[InfoUser])} {
			if d != "" && mounts[d] {
				in.Mounts = append(in.Mounts, InfoMount{Guest: d})
			}
		}
	}
	in.Persist = persistence(in.Mounts)
	in.Sudo = rec[InfoSudo] != "no"
	if rec[InfoNested] == "yes" {
		in.Nested = true
		in.KVM = kvmState(rec[InfoUser])
	}
	if v, ok := rec[InfoUserNS]; ok {
		userns := v == "yes"
		in.UserNS = &userns
	}

	r := &in.Resources
	r.CPUs = numCPU()
	mem := readMeminfo(readString("/proc/meminfo"))
	r.MemTotalMiB, r.MemAvailableMiB = mem["MemTotal"]>>20, mem["MemAvailable"]>>20
	if l, err := strconv.ParseUint(strings.TrimSpace(readString("/sys/fs/cgroup/memory.max")), 10, 64); err == nil {
		r.MemLimitMiB = l >> 20
	}
	if kernel != InfoKernelOwn {
		if u, err := strconv.ParseUint(strings.TrimSpace(readString("/sys/fs/cgroup/memory.current")), 10, 64); err == nil {
			r.MemUsedMiB = u >> 20
		}
	}
	if total, free, err := statFS(path("/")); err == nil {
		r.DiskTotalMiB, r.DiskFreeMiB = total>>20, free>>20
	}
	if _, ok := cmdline[cmdlineReclaim]; ok {
		r.Balloon = true
		r.Reclaimd = reclaimdRuns()
	}

	for _, h := range infoHelpers {
		if fi, err := os.Stat(path(h.path)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			in.Helpers = append(in.Helpers, InfoHelper{Command: h.path[strings.LastIndexByte(h.path, '/')+1:], Usage: h.usage, What: h.what})
		}
	}
	applied := readApplied().Features
	for n := range applied {
		in.Features = append(in.Features, n)
	}
	slices.Sort(in.Features)
	if _, err := os.Stat(path(CustomFile)); err == nil {
		in.Custom = CustomFile
		if b, err := os.ReadFile(path(CustomStateFile)); err == nil {
			_, in.CustomUser, _ = strings.Cut(strings.TrimSpace(string(b)), " ")
		}
	}
	// Nested is recorded where it can be on (InfoNested).
	_, canKVM := rec[InfoNested]
	in.Available, in.Own = availableFeatures(applied, Machine{Kind: kind, Distro: rec[InfoLinux], CanKVM: canKVM})
	return in, nil
}

// availableFeatures are the features of the machine's catalog not in
// applied that resolve on its distro and that a machine like m (its
// Kind, Distro: the settings name, CanKVM) can have at all
// (Requires.Possible, as setup checks it), and the user's own of the
// catalog, each sorted; none if the catalog or distro is unknown.
func availableFeatures(applied map[string]AppliedFeature, m Machine) (avail, own []string) {
	cat, err := Catalog()
	if err != nil {
		return nil, nil
	}
	t, err := ReadTarget()
	if err != nil {
		return nil, nil
	}
	for _, n := range slices.Sorted(maps.Keys(cat)) {
		if cat[n].User {
			own = append(own, n)
		}
		if _, ok := applied[n]; ok {
			continue
		}
		if cat[n].Requires.Possible(m, CatalogLookup(cat)) != "" {
			continue
		}
		if _, err := Resolve(cat, []string{n}, t); err == nil {
			avail = append(avail, n)
		}
	}
	return avail, own
}

// timedNetwork is the mode in force at now of the record's network mode
// and its timed switch (InfoNetworkUntil, InfoNetworkAfter: none if
// either is empty or wrong): before its end mode, until then, and after;
// after it the mode after (no until).
func timedNetwork(mode, untilRec, afterRec string, now time.Time) (string, time.Time, string) {
	u, err := strconv.ParseInt(untilRec, 10, 64)
	if err != nil || u <= 0 || afterRec == "" {
		return mode, time.Time{}, ""
	}
	if now.Unix() < u {
		return mode, time.Unix(u, 0), afterRec
	}
	return afterRec, time.Time{}, ""
}

// setTimed adds to in's Network that its mode lasts until until, then
// it is after's.
func setTimed(in *Info, until time.Time, after string) {
	n := &in.Network
	if n.Mode == "" {
		return
	}
	n.until, n.Until, n.After = until, until.Local().Format(time.RFC3339), after
	n.Summary = fmt.Sprintf("%s until %s, then %s by itself (a timed switch made on the host; only the host changes it). Now: %s",
		n.Mode, until.Local().Format("15:04"), after, n.Summary)
}

// setNetwork fills in's Network for mode, with the host alias and the
// default gateway.
func setNetwork(in *Info, mode, alias, gw string) {
	n := &in.Network
	n.Mode = mode
	switch mode {
	case "internet":
		n.Internet, n.Gateway = true, gw
		n.Summary = "the internet: yes; the LAN and the host: no"
	case "all":
		n.Internet, n.LAN, n.Host, n.Gateway, n.HostAlias = true, true, true, gw, alias
		n.Summary = "the internet, the LAN and the host: yes"
		if alias != "" {
			n.Summary += "; the host's localhost (127.0.0.1) is at " + alias
		} else {
			n.Summary += " (no host alias known)"
		}
	case "filtered":
		n.Rules, n.Gateway, n.HostAlias = true, gw, alias
		n.Summary = "only what the project's network rules allow (no proxy: the DNS answers only the names they allow, " +
			"HTTP and HTTPS must carry such a name)"
		if alias != "" {
			n.Summary += "; the host's localhost (127.0.0.1) is at " + alias + " for rules for host"
		}
		n.Summary += "; to change them, on the host: vmchamp filter"
	case "closed":
		n.Summary = "none: no network card"
	default:
		n.Mode = ""
		n.Summary = "unknown (the host's vmchamp has not recorded it: run vmchamp start there)"
	}
}

// persistence says what survives replacing the machine.
func persistence(mounts []InfoMount) string {
	rest := "The rest of the disk goes with the machine (vmchamp rm, a new base, a change that needs a new machine)."
	if len(mounts) == 0 {
		return "Nothing here is the host's. " + rest
	}
	dirs := make([]string, len(mounts))
	for i, m := range mounts {
		dirs[i] = m.Guest
	}
	return strings.Join(dirs, " and ") + " are the host's: they survive replacing the machine. " + rest
}

// recordedMounts are InfoFile's mount= lines.
func recordedMounts(file string) []InfoMount {
	var ms []InfoMount
	for _, l := range strings.Split(file, "\n") {
		v, ok := strings.CutPrefix(l, InfoMountKey+"=")
		if !ok {
			continue
		}
		if strings.HasPrefix(v, "/") {
			ms = append(ms, InfoMount{Guest: v})
		}
	}
	return ms
}

// WriteInfo writes in as JSON with asJSON, else as terse text, one line
// per item as vmchamp status does; verbose adds a short line on what an
// item means; color: the network mode in its color (ui.Mode).
func WriteInfo(w io.Writer, in *Info, asJSON, verbose, color bool) error {
	if asJSON {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(in)
	}
	var b strings.Builder
	var kv ui.KVList
	line := func(label, format string, a ...any) { kv.Add(label, format, a...) }
	explain := func(s string) {
		if verbose {
			kv.Add("", "%s", ui.Dim(s))
		}
	}
	vm := in.Kernel == InfoKernelOwn // its CPUs, memory and disk are its own

	head := []string{in.Kind}
	if in.Engine != "" {
		head[0] = in.Engine + " " + in.Kind
	}
	if d := in.distroShort; d != "" {
		head = append(head, d)
	} else if in.Distro != "" {
		head = append(head, in.Distro)
	}
	head = append(head, "vmchamp "+in.Version)
	fmt.Fprintf(&b, "%s  %s\n", ui.Bold(in.Name), strings.Join(head, " · "))
	if verbose {
		fmt.Fprintln(&b, ui.Dim("a vmchamp machine; vmchamp-info --json says all of this for programs"))
	}
	b.WriteString("\n")

	n := in.Network
	// The mode in its color, as the prompt has it (ui.ModeSGR); a timed
	// switch's with its end and the mode after.
	mode, only := ui.Mode(n.Mode, color), " only"
	if n.After != "" {
		mode += " until " + n.until.Local().Format("15:04") + ", then " + n.After
		only = ""
	}
	switch n.Mode {
	case "internet":
		line("network", "%s%s", mode, only)
		explain("reaches the internet, not the LAN nor the host's ports")
	case "all":
		if n.HostAlias != "" {
			line("network", "%s · host at %s", mode, n.HostAlias)
			explain("reaches the internet, the LAN and the host's 127.0.0.1 at " + n.HostAlias)
		} else {
			line("network", "%s", mode)
			explain("reaches the internet, the LAN and the host")
		}
	case "filtered":
		if in.Filter != nil {
			line("network", "%s · %s (change them on the host: vmchamp filter)", mode, in.Filter.RulesCount())
		} else {
			line("network", "%s · rules (change them on the host: vmchamp filter)", mode)
		}
		if in.FilterError != "" {
			line("rules", "%s", in.FilterError)
		}
		explain("only what the project's network rules allow; names by name: the DNS answers only those, no proxy needed")
		explain("vmchamp-info filter shows them, filter test <target> which one decides, filter blocked what was refused")
		if n.HostAlias != "" {
			line("host", "%s", n.HostAlias)
			explain("the host's 127.0.0.1, for rules for @host (allow ip/tcp @host:5432)")
		}
	case "closed":
		line("network", "%s · no network", mode)
		explain("no network card")
	default:
		line("network", "unknown (run vmchamp start on the host)")
	}
	if n.After != "" {
		explain("for a while, opened on the host (vmchamp network --for); at the end it is " + n.After + " again by itself")
	}
	if n.Gateway != "" && n.Mode != "closed" {
		line("gateway", "%s", n.Gateway)
		explain("netd: the default route and DNS")
	}

	if len(in.Mounts) == 0 {
		line("mounts", "none")
	}
	for i, m := range in.Mounts {
		label := ""
		if i == 0 {
			label = "mounts"
		}
		line(label, "%s", m.Guest)
	}
	explain("kept when the machine is replaced; the rest of the disk is not")

	if in.Sudo {
		line("sudo", "yes")
		explain("sudo without a password (vmchamp setup: sudo)")
	} else {
		line("sudo", "no · root only from the host (ssh %s.root)", cmp.Or(in.Name, "NAME"))
		explain("no root in here: packages come from the features (vmchamp setup on the host)")
		explain("setuid helpers such as sudo, su and pkexec are disabled (no setuid bit)")
	}

	if in.Nested {
		switch in.KVM {
		case KVMUsable:
			line("nested", "yes · /dev/kvm usable")
		case KVMNextLogin:
			line("nested", "yes · /dev/kvm from the next login (group kvm)")
		case KVMMissing:
			line("nested", "yes · no /dev/kvm (the host's nested virtualization is off)")
		default:
			line("nested", "yes · /dev/kvm not usable (not in group kvm)")
		}
		explain("VMs in here with KVM (QEMU, vmchamp): the user is in group kvm (vmchamp setup: nested)")
	}

	if in.UserNS != nil {
		if *in.UserNS {
			line("userns", "yes · for a feature (podman, chrome): rootless containers, browser sandboxes")
		} else {
			line("userns", "no · unshare -U and rootless containers are refused")
			explain("the features podman and chrome turn them on (vmchamp setup on the host)")
		}
	}

	// A vm's are its own; a container shares the engine host's CPUs and
	// disk, and its memory is its cgroup's: what it uses, of its limit.
	r := in.Resources
	if vm {
		line("cpus", "%d", r.CPUs)
	} else {
		line("cpus", "%d (shared)", r.CPUs)
	}
	var mem string
	switch {
	case vm:
		mem = usedOf(r.MemAvailableMiB, r.MemTotalMiB)
	case r.MemLimitMiB != 0:
		mem = usedOf(r.MemLimitMiB-min(r.MemUsedMiB, r.MemLimitMiB), r.MemLimitMiB)
	default:
		// No limit of its own: of the engine host's memory.
		mem = usedOf(r.MemTotalMiB-min(r.MemUsedMiB, r.MemTotalMiB), r.MemTotalMiB) + " (shared)"
	}
	if r.Balloon {
		mem += " · balloon"
		if r.Reclaimd {
			mem += ", reclaimd"
		}
	}
	line("memory", "%s", mem)
	if r.Balloon {
		explain("what the machine frees goes back to the host")
	}
	if r.DiskTotalMiB != 0 {
		shared := ""
		if !vm {
			shared = " (shared)"
		}
		line("disk", "%s%s", usedOf(r.DiskFreeMiB, r.DiskTotalMiB), shared)
	}
	if len(in.Features) > 0 {
		line("features", "%s", strings.Join(in.Features, " "))
	} else {
		line("features", "none")
	}
	explain("from the setting features= (vmchamp setup on the host), in a cached layer")
	if in.Custom != "" {
		c := in.Custom
		if in.CustomUser != "" {
			c += " · run_user " + in.CustomUser
		}
		line("custom", "%s", c)
		explain("the project's custom setup: vmchamp setup on the host edits it, vmchamp logs --custom shows its output")
	}
	if len(in.Available) > 0 {
		names := make([]string, len(in.Available))
		for i, n := range in.Available {
			names[i] = n
			if slices.Contains(in.Own, n) {
				names[i] += " (yours)"
			}
		}
		line("available", "%s · more via vmchamp setup on the host", strings.Join(names, " "))
		explain("features this machine can have; yours are the host's ~/.config/vmchamp/features")
	}
	if len(in.Helpers) > 0 {
		names := make([]string, len(in.Helpers))
		for i, h := range in.Helpers {
			names[i] = h.Command
		}
		line("helpers", "%s · each has --help", strings.Join(names, ", "))
		for _, h := range in.Helpers {
			explain(h.Usage + ": " + h.What)
		}
	}
	kv.Write(&b)
	_, err := io.WriteString(w, b.String())
	return err
}

// usedOf is used/total of total MiB with free of them free, as vmchamp
// ls says it: one unit at the end when both have it (0.2/1.9 GiB), else
// each its own (381 MiB/1.5 GiB).
func usedOf(free, total uint64) string {
	used := total - min(free, total)
	switch {
	case total < 1024:
		return fmt.Sprintf("%d/%d MiB", used, total)
	case used < 1024:
		return fmt.Sprintf("%d MiB/%s", used, mib(total))
	}
	return fmt.Sprintf("%.1f/%s", float64(used)/1024, mib(total))
}

// mib is n MiB in GiB from 1 GiB on.
func mib(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d MiB", n)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/1024)
}

// guestVersion says which vmchamp bi is, as on the host
// (version.String): a release's version, else "dev-<commit>".
func guestVersion(bi *debug.BuildInfo) string { return version.Of(bi) }

// parseCmdline is a kernel command line's parameters (a bare one: "").
// A value in double quotes may hold spaces.
func parseCmdline(s string) map[string]string {
	m := map[string]string{}
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t\n")
		if s == "" {
			break
		}
		i, quoted := 0, false
		for ; i < len(s); i++ {
			if s[i] == '"' {
				quoted = !quoted
			} else if !quoted && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
				break
			}
		}
		k, v, _ := strings.Cut(s[:i], "=")
		m[k] = strings.ReplaceAll(v, `"`, "")
		s = s[i:]
	}
	return m
}

// osRelease is os-release's PRETTY_NAME (else its NAME), and short: its
// ID and VERSION_ID (debian 13).
func osRelease(s string) (pretty, short string) {
	kv := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok {
			continue
		}
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		} else {
			v = strings.Trim(v, `'"`)
		}
		kv[k] = v
	}
	pretty, short = kv["PRETTY_NAME"], strings.TrimSpace(kv["ID"]+" "+kv["VERSION_ID"])
	if pretty == "" {
		pretty = kv["NAME"]
	}
	return pretty, short
}

// defaultGateway is the gateway of /proc/net/route's default route, ""
// without one.
func defaultGateway(route string) string {
	for _, l := range strings.Split(route, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || f[1] != "00000000" {
			continue
		}
		g, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil || g == 0 {
			continue
		}
		// Little endian, as the kernel stores it on x86 and arm64.
		return fmt.Sprintf("%d.%d.%d.%d", g&0xff, g>>8&0xff, g>>16&0xff, g>>24)
	}
	return ""
}

// mountPoints are the mount points of a mountinfo.
func mountPoints(mountinfo string) map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(mountinfo, "\n") {
		f := strings.Fields(l)
		if len(f) < 5 {
			continue
		}
		m[unescapeMount(f[4])] = true
	}
	return m
}

// unescapeMount undoes mountinfo's octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// homeOf is user's home in /etc/passwd; without a user, the one of this
// process's uid.
func homeOf(user string) string {
	uid := strconv.Itoa(os.Getuid())
	for _, l := range strings.Split(readString("/etc/passwd"), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 7 {
			continue
		}
		if (user != "" && f[0] == user) || (user == "" && f[2] == uid) {
			return f[5]
		}
	}
	return ""
}

// reclaimdRuns tells whether a process runs `vmchamp internal reclaimd` from the
// guest binary.
func reclaimdRuns() bool {
	ents, err := os.ReadDir(path("/proc"))
	if err != nil {
		return false
	}
	want := []byte("/.vmchamp/vmchamp\x00internal\x00reclaimd\x00")
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(path("/proc/" + e.Name() + "/cmdline"))
		if err == nil && bytes.Equal(b, want) {
			return true
		}
	}
	return false
}

// kvmState is Info.KVM: whether /dev/kvm (under Root) is usable by
// whoever asks, else whether user is in group kvm (/etc/group) and
// gets it at the next login.
func kvmState(user string) string {
	if !exists("/dev/kvm") {
		return KVMMissing
	}
	if kvmAccess(path("/dev/kvm")) {
		return KVMUsable
	}
	for _, l := range strings.Split(readString("/etc/group"), "\n") {
		f := strings.Split(l, ":")
		if len(f) == 4 && f[0] == "kvm" && user != "" && slices.Contains(strings.Split(f[3], ","), user) {
			return KVMNextLogin
		}
	}
	return KVMDenied
}

// readKV reads key=value lines; a missing file is empty.
func readKV(file string) map[string]string {
	m := map[string]string{}
	f, err := os.Open(file)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

// readMeminfo reads /proc/meminfo's "Key:   n kB" lines, as bytes.
func readMeminfo(s string) map[string]uint64 {
	m := map[string]uint64{}
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(l, ":")
		f := strings.Fields(v)
		if !ok || len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n <<= 10
		}
		m[k] = n
	}
	return m
}

// readString is the file p under Root, "" if it cannot be read.
func readString(p string) string {
	b, _ := os.ReadFile(path(p))
	return string(b)
}

// exists tells whether p is there under Root.
func exists(p string) bool {
	_, err := os.Lstat(path(p))
	return !errors.Is(err, fs.ErrNotExist) && err == nil
}
