package settings

// vmchamp setup KEY=VALUE…: a key of the settings file set from the
// command line, checked as the form checks what is typed on its row.

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// SetupKeys are the keys setup KEY=VALUE sets: those of the settings
// file but what vmchamp keeps itself (managedKeys), in the file's order.
func SetupKeys() []string {
	var ks []string
	for _, kv := range (&Settings{}).pairs() {
		if !managedKeys[kv[0]] {
			ks = append(ks, kv[0])
		}
	}
	return ks
}

// ApplyOrder is the order setup KEY=VALUE applies its keys in, whatever
// the command line's: SetupKeys' (backend before network and sizes), but
// features last, so their checks see the gpu, distro and sudo given beside
// them (setup gpu=native features=desktop-gpu distro=cachyos).
func ApplyOrder() []string {
	ks := slices.DeleteFunc(SetupKeys(), func(k string) bool { return k == "features" })
	return append(ks, "features")
}

// KeyHelp is what key means, one line without a period: for the shell
// completion of setup KEY=VALUE.
func KeyHelp(key string) string { return keyHelp[key] }

var keyHelp = map[string]string{
	"name":       "the machine name: its VM or container and ssh alias",
	"distro":     "the Linux the machine runs",
	"arch":       "the machine's architecture: the host's, or arm64 on an amd64 Linux host (an emulated vm, experimental)",
	"backend":    "vm (a VM of its own) or container (of the host's engine)",
	"cpus":       "the VM's CPUs",
	"memory":     "the VM's memory in MiB (setup takes 8G or 512M too)",
	"disk":       "the VM's disk in GiB",
	"nested":     "VMs inside the VM (nested KVM)",
	"balloon":    "the VM gives the memory it frees back to the host",
	"network":    "what the machine reaches: all, internet, filtered or closed; internet-until-stop, all-until-stop: the running machine until it stops",
	"features":   "what is installed into the machine, by commas",
	"mounts":     "host dirs the machine gets, read-only unless :rw, by commas (vmchamp mounts add)",
	"devices":    "host USB devices the machine gets, as vendor:product[:serial], by commas",
	"gpu":        "the VM's GPU: off, or native (the host's AMD GPU; vmchamp start --desktop)",
	"gpu_memory": "with gpu native: the most GPU memory the VM may take, as 8G; default: a quarter of the host's",
	"clone":      "/work is a git repo of the machine itself",
	"sudo":       "the machine user has sudo",
	"clipboard":  "vmchamp-copy may set the host's clipboard: yes, quiet or no",
	"notify":     "vmchamp-notify may show notices on the host: yes or no",
	"auth":       "logins the machine gets from vmchamp auth: claude, codex (both experimental), ssh (chosen keys of the vmchamp ssh agent), by commas",
	"ssh_keys":   "keys of the vmchamp ssh agent the machine may use (auth = ssh), NAME or NAME:confirm, by commas (vmchamp auth ssh add)",
	"git_name":   "the git user.name the machine takes over",
	"git_email":  "the git user.email the machine takes over",
}

// KeyKind names the type of key's value in the file, for the help: "a
// string", "a whole number", "true or false", a list.
func KeyKind(key string) string { return keyKinds[key].Want() }

// Set sets key of s to v for setup KEY=VALUE on h, checked as the form
// checks typed values (backend also resets an unsupported network).
// Booleans take true/false, yes/no, on/off. Unknown and managed keys are
// errors. name is checked for syntax only; the caller checks it is free.
func (s *Settings) Set(h Host, key, v string) error {
	if !slices.Contains(SetupKeys(), key) {
		return fmt.Errorf("unknown key %q: the keys are %s", key, strings.Join(SetupKeys(), ", "))
	}
	if sizeKeys[key] && !s.Sizes().Has(key) {
		return fmt.Errorf("%s: not with backend %s, which takes what the host has", key, s.Backend)
	}
	err := s.set(h, key, v)
	if err != nil && key == "features" && strings.Contains(err.Error(), "feature") {
		return err // it names the feature: "features: " would say it twice
	}
	if err != nil {
		return fmt.Errorf("%s: %v", key, err)
	}
	return nil
}

// set is Set without its checks of the key.
func (s *Settings) set(h Host, key, v string) error {
	switch key {
	case "name":
		if !project.ValidName(v) {
			return fmt.Errorf("%q is not a name: lowercase letters, digits, - and _, at most 32", v)
		}
		if project.Reserved(v) {
			return fmt.Errorf("%s: give another name", project.ReservedWhy(v))
		}
		s.Name = v
	case "distro":
		d, err := distroNamed(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.Join(KeyValues(h, "distro"), ", "))
		}
		s.Distro = d.Name
	case "arch":
		a, err := parseArch(v)
		if err != nil {
			return err
		}
		s.Arch = a
	case "backend":
		b, err := parseBackend(h, v)
		if err != nil {
			return err
		}
		s.Backend = b
		s.fixNetwork(h.Vsock)
		if engine.CapsOf(b).Kind != engine.KindVM {
			s.GPU = "" // a vm's only
		}
	case "cpus":
		return setInt(&s.CPUs, cpusParser(h))(v)
	case "memory":
		return setInt(&s.MemMiB, memParser(h))(v)
	case "disk":
		return setInt(&s.DiskGiB, parseDisk)(v)
	case "network":
		if mode, ok := ParseUntilStop(v); ok {
			if !slices.Contains(engine.CapsOf(s.Backend).Networks(h.Vsock), mode) {
				return fmt.Errorf("%q: %s has no network %s", v, s.Backend, mode)
			}
			s.NetworkUntilStop = mode
			return nil
		}
		n, err := parseNetwork(s.Backend, h.Vsock, v)
		if err != nil {
			return err
		}
		s.Network, s.NetworkUntilStop = n, ""
	case "features":
		return s.setFeatures(h, v)
	case "mounts":
		es, err := mounts.ParseList(v)
		if err != nil {
			return err
		}
		s.Mounts = mounts.FormatList(es)
	case "devices":
		ds, err := usb.ParseList(v)
		if err != nil {
			return err
		}
		s.Devices = usb.FormatList(ds)
	case "gpu":
		g, err := engine.ParseGPU(v)
		if err != nil {
			return err
		}
		if g != "" && engine.CapsOf(s.Backend).Kind != engine.KindVM {
			return fmt.Errorf("only with backend %s (setup backend=%s gpu=%s)", engine.BackendVM, engine.BackendVM, g)
		}
		if why := noGPU(); g == engine.GPUNative && why != "" {
			return fmt.Errorf("%s is not available on this host (%s)", g, why)
		}
		s.GPU = g
		if g == "" {
			s.GPUMemMiB = 0 // goes with it
		}
	case "gpu_memory":
		if v = strings.TrimSpace(v); v == "default" || v == "0" {
			s.GPUMemMiB = 0
			return nil
		}
		if s.GPU == "" {
			return errors.New("only with gpu=native (setup gpu=native gpu_memory=" + v + ")")
		}
		b, err := runcfg.ParseMemory(v)
		if err != nil || b < 512<<20 {
			return fmt.Errorf("%q is not an amount of memory: at least 512M, as 8G", v)
		}
		s.GPUMemMiB = int(b >> 20)
	case "clipboard":
		c, err := ParseClipboard(strings.ToLower(strings.TrimSpace(v)))
		if err != nil {
			return err
		}
		s.Clipboard = c
	case "notify":
		on, err := ParseNotify(strings.ToLower(strings.TrimSpace(v)))
		if err != nil {
			return err
		}
		s.NoNotify = !on
	case "auth":
		ts, err := ParseAuth(strings.ToLower(strings.TrimSpace(v)))
		if err != nil {
			return err
		}
		s.Auth = ts
	case "ssh_keys":
		ks, err := ParseSSHKeys(strings.ToLower(strings.TrimSpace(v)))
		if err != nil {
			return err
		}
		s.SSHKeys = ks
	case "git_name", "git_email":
		if strings.ContainsAny(v, "\n\r") {
			return fmt.Errorf("%q is more than one line", v)
		}
		if key == "git_name" {
			s.GitName = v
		} else {
			s.GitEmail = v
		}
	default: // the booleans
		b, err := parseYesNo(v)
		if err != nil {
			return err
		}
		switch key {
		case "nested":
			s.Nested = b
		case "balloon":
			s.Balloon = b
		case "clone":
			if b && !h.Git {
				return fmt.Errorf("%s", noGitHelp)
			}
			s.Clone = b
		case "sudo":
			s.NoSudo = !b
		}
	}
	return nil
}

// parseYesNo reads a boolean of the command line: true or false, yes or
// no, on or off.
func parseYesNo(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on":
		return true, nil
	case "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%q is not true or false", v)
}

// KeyValues are the values shell completion offers for setup KEY=VALUE on
// h, none for free text (name, git_name, git_email). For sizes: the presets'
// CPUs, memory steps up to MemCap, disks 50 to 250 GiB.
func KeyValues(h Host, key string) []string {
	switch key {
	case "distro":
		var ns []string
		for _, d := range append(supportedDistros(), moreDistros()...) {
			ns = append(ns, d.Name)
		}
		return ns
	case "arch":
		return plan.Arches
	case "backend":
		return h.Backends()
	case "network":
		ns := engine.CapsOf(engine.BackendVM).Networks(true)
		return append(ns, untilStopValues(ns)...)
	case "features":
		var ns []string
		for _, c := range h.Features {
			ns = append(ns, c.Name)
		}
		return append(ns, "none")
	case "clipboard":
		var cs []string
		for _, c := range Clipboards {
			cs = append(cs, c.String())
		}
		return cs
	case "notify":
		return []string{"yes", "no"}
	case "gpu":
		return engine.GPUModes
	case "gpu_memory":
		return []string{"default", "4G", "8G", "16G"}
	case "auth":
		return append(slices.Clone(AuthTools), "none")
	case "cpus":
		return cpusValues(h)
	case "memory":
		return memValues(h)
	case "disk":
		return []string{"50G", "100G", "150G", "200G", "250G"}
	case "nested", "balloon", "clone", "sudo":
		return []string{"true", "false"}
	}
	return nil
}

// cpuSteps are the CPU counts the completion offers, up to the host's.
var cpuSteps = []int{1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64, 96, 128, 192, 256}

// cpusValues are cpus' values on h: the steps up to h.CPUs, and h.CPUs
// itself (the most); without a known count, the steps to 16.
func cpusValues(h Host) []string {
	most := h.CPUs
	if most <= 0 {
		most = 16
	}
	var ns []string
	for _, n := range cpuSteps {
		if n < most {
			ns = append(ns, strconv.Itoa(n))
		}
	}
	return append(ns, strconv.Itoa(most))
}

// memSteps are the memory sizes in GiB the completion offers: the
// presets' (4, 8, 16) and a few between and above.
var memSteps = []int{2, 4, 6, 8, 12, 16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512}

// memValues are memory's values on h: the steps below MemCap, then
// MemCap itself, the most the form and setup take; on a host of
// unknown memory the steps up to 64 GiB.
func memValues(h Host) []string {
	c := MemCap(h)
	var ms []string
	for _, g := range memSteps {
		if c == 0 && g > 64 || c > 0 && g<<10 >= c {
			break
		}
		ms = append(ms, memValue(g<<10))
	}
	if c > 0 {
		ms = append(ms, memValue(c))
	}
	return ms
}

// memValue is mib as setup memory= takes it, short: "8G", else "768M".
func memValue(mib int) string {
	if mib%1024 == 0 {
		return strconv.Itoa(mib>>10) + "G"
	}
	return strconv.Itoa(mib) + "M"
}

// CurrentValue is key's value in s as setup KEY=VALUE takes it, for the
// completion to offer first: the sizes cpus, memory and disk where s's
// backend has them; "" for other keys and without settings (nil).
func CurrentValue(s *Settings, key string) string {
	if s != nil && key == "mounts" {
		return s.Mounts
	}
	if s != nil && key == "devices" {
		return s.Devices
	}
	if s == nil || !sizeKeys[key] || !s.Sizes().Has(key) {
		return ""
	}
	switch {
	case key == "cpus" && s.CPUs > 0:
		return strconv.Itoa(s.CPUs)
	case key == "memory" && s.MemMiB > 0:
		return memValue(s.MemMiB)
	case key == "disk" && s.DiskGiB > 0:
		return strconv.Itoa(s.DiskGiB) + "G"
	}
	return ""
}
