// Package settings holds what vmchamp setup asks for a project (resources,
// permissions, git identity, ssh agent), kept on the host as TOML
// (project.SettingsFile). Timezone and locale are always the host's.
package settings

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

type Settings struct {
	// Name is the machine's name (VM and ssh alias); "" is the project's
	// directory name. Asked by vmchamp's setup, not by Ask.
	Name string
	// CPUs, MemMiB, DiskGiB and Nested apply only to a VM: a container takes
	// what the host has, and its settings neither save nor read them.
	CPUs   int
	MemMiB int
	Nested bool // the VM can run its own VMs (/dev/kvm)
	// Balloon: the VM gives freed memory (free page reporting) and idle page
	// cache (reclaimd) back to the host. On unless balloon=false.
	Balloon bool
	// Network is what the machine reaches, one of its Backend's
	// engine.Networks: NetAll (internet, LAN, host loopback), NetInternet,
	// NetFiltered (only what the project's network rules allow, enforced by
	// netd) or NetClosed (nothing).
	Network string
	// NetworkUntilStop, if not "", is a mode for the running machine only
	// until it stops (setup network=internet-until-stop, the form's
	// "internet (until stop)"): neither saved nor read; Network stays.
	NetworkUntilStop string
	// Clone: /work is the machine's own git repo in its home, not the project
	// directory (git push vmchamp / vmchamp pull carry commits), so the
	// machine cannot write the project's .git (hooks, config) that host git runs.
	Clone bool
	// CloneID names the branches vmchamp pull fetches the machine's
	// repo into (<name>-<id>/<branch>): random, made by the first pull,
	// so a new repo (rm removes it with the settings) gets new branches.
	CloneID string
	// NoSudo: the machine's user gets no sudo, nor any other way to
	// root (sudo=false; the default is sudo). Packages then come from
	// Features, installed as root; root is the host's
	// only (ssh root.NAME.vmchamp). Changing it is a new machine: one that had
	// sudo may hold whatever root left there.
	NoSudo bool
	// Clipboard is whether vmchamp-copy in the machine may set the
	// host's clipboard: yes (the default, a desktop notification tells
	// each copy), quiet (without one) or no. The bridge reads it at
	// each copy: no new machine.
	Clipboard Clipboard
	// NoNotify: vmchamp-notify in the machine shows nothing on the host
	// (notify = "no"; the default is yes). The bridge reads it at each
	// notice: no new machine.
	NoNotify bool
	// Auth are the tools whose login of vmchamp auth the machine gets
	// (AuthTools; the default is none). claude: Claude Code gets the
	// access token of vmchamp auth claude (experimental; the bridge reads
	// it live: no new machine). codex: the same for OpenAI's Codex CLI
	// (vmchamp auth codex). ssh: vmchamp's own ssh agent with the keys
	// of SSHKeys only, through the machine's bridge (AuthSSH; package
	// sshagent; the ssh entry start writes).
	Auth []string
	// SSHKeys are the keys of vmchamp's ssh agent the machine may use
	// (auth = ssh): names of vmchamp auth ssh add, each with ":confirm"
	// if every use asks the user first (SSHKey). Sorted, each name once.
	SSHKeys []string
	// DiskGiB is the size of the VM's storage disk: the image, changes to
	// its root (packages) and guest-only volumes such as Docker's data.
	DiskGiB int

	// Features are the guest features the layer build installs, names sorted
	// and comma-separated ("" none; FeatureNames). The layer is cached and
	// shared by projects with the same base and features. Changing them is a
	// new machine.
	Features string
	// Mounts are the project's extra host dirs (package mounts), beside
	// vmchamp's config's for every machine: mounts.FormatList's form
	// ("" none; MountEntries).
	Mounts string
	// MountsKey, once start or setup resolved the mounts (global and
	// the project's) for this host (MountsResolved), is their
	// mounts.Key: VM has it then, so another one is a change of the
	// machine. Not resolved, VM leaves it out.
	MountsKey      string
	MountsResolved bool
	// Devices are the host's USB devices the machine gets (package usb):
	// usb.FormatList's form, "" none (DeviceSpecs). A vm plugs them in
	// and out live; a container makes their nodes live too.
	Devices string
	// GPU is a vm's GPU (engine.ParseGPU: "" none, engine.GPUNative:
	// the host's AMD GPU by DRM native context, shown by vmchamp's own
	// viewer). A vm takes it at its next start.
	GPU string
	// GPUMemMiB is a GPU machine's GPU memory budget in MiB (setting
	// gpu_memory; 0: the default, a quarter of the host's memory;
	// engine.GPUMemMiB).
	GPUMemMiB int

	// Distro is the plan.Distro Name the machine runs; "" is plan.Distros[0].
	Distro string
	// Arch is the machine's GOARCH (plan.Arches) if not the host's, which
	// is "": emulated, a vm only (arch.go). Another one is a new machine.
	Arch string

	// Backend is what runs the machine, one of engine.Backends.
	Backend string
	// Engine and EngineHost are a container machine's engine
	// (engine.KindDocker or KindPodman) and socket (unix://…, tcp://…),
	// recorded by setup or the first start; every command then uses them,
	// whatever DOCKER_HOST says. "": not recorded yet. VMs have neither.
	Engine, EngineHost string

	// Template names the template the settings started from (setup --from),
	// "" none: only for status, they may differ from it since.
	Template string

	// Taken over from the host into the machine (plan.Setup, at every start);
	// "" leaves each out.
	GitName, GitEmail string
	// Always the host's (TakeHost): neither asked nor saved.
	Timezone string // e.g. Europe/Berlin
	Locale   string // e.g. de_DE.UTF-8
}

// TakeHost sets what the machine always takes over from the host, h:
// timezone and locale.
func (s *Settings) TakeHost(h Host) { s.Timezone, s.Locale = h.Timezone, h.Locale }

// Linux returns the plan.Distro s names, the default if none (Parse
// takes no unknown name).
func (s *Settings) Linux() *plan.Distro {
	if d := plan.DistroByName(s.Distro); d != nil {
		return d
	}
	return plan.Distros[0]
}

// Image is what of s the machine takes over from the host besides the
// Distro: the timezone and locale go into the base image, and changing
// them means another one; the git identity plan.Setup puts in at every start.
func (s *Settings) Image() plan.Host {
	return plan.Host{GitName: s.GitName, GitEmail: s.GitEmail, Timezone: s.Timezone, Locale: s.Locale, Arch: s.MachineArch()}
}

// Sizes are the size settings s's backend takes (Caps.Sizes): a vm's
// cpus, memory, disk, nested and balloon; a container's none, it takes
// what the host has.
func (s *Settings) Sizes() engine.SizeSet { return engine.CapsOf(s.Backend).Sizes }

// OnEngine tells whether the machine is a container of a container
// engine (Caps.HostEngine), which the settings' engine keys record.
func (s *Settings) OnEngine() bool { return engine.CapsOf(s.Backend).HostEngine }

// VM is what of s the backend fixes when it creates the machine, keyed and
// valued as engine.SettingLabel records it (memory in MiB): changing it
// means a new machine, except what Resize changes (engine.Resizable). Sizes
// only those the backend takes.
func (s *Settings) VM() map[string]string {
	vm := map[string]string{
		"features": s.Features,
		"network":  s.Network,
		"clone":    strconv.FormatBool(s.Clone),
		"persist":  "true", // the home is always on the host
		"sudo":     strconv.FormatBool(!s.NoSudo),
	}
	if s.MountsResolved {
		vm["mounts"] = s.MountsKey
	}
	if s.Devices != "" {
		// A USB controller (vm: at its next boot) or a container's
		// device rule (made with it); the devices themselves are live.
		// Only when there are some: machines without stay as they are.
		vm["usb"] = "true"
	}
	if s.GPU != "" {
		vm["gpu"] = s.GPU // the same: only when set
		if s.GPUMemMiB > 0 {
			vm["gpu_memory"] = strconv.Itoa(s.GPUMemMiB)
		}
	}
	for _, k := range s.Sizes() {
		vm[k] = s.sizeValue(k)
	}
	return vm
}

// sizeValue is s's size setting k (engine.SizeCPUs, ...) as VM and
// engine.SettingLabel have it.
func (s *Settings) sizeValue(k string) string {
	switch k {
	case engine.SizeCPUs:
		return strconv.Itoa(s.CPUs)
	case engine.SizeMemory:
		return strconv.Itoa(s.MemMiB)
	case engine.SizeDisk:
		return strconv.Itoa(s.DiskGiB)
	case engine.SizeNested:
		return strconv.FormatBool(s.Nested)
	case engine.SizeBalloon:
		return strconv.FormatBool(s.Balloon)
	}
	return ""
}

// Load reads path; a missing file is nil without error (setup has not run).
func Load(path string) (*Settings, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w (vmchamp setup writes it anew)", path, err)
	}
	return s, nil
}

// Save writes s to path, for the project in dir (a comment, for whoever
// opens the file).
func (s *Settings) Save(path, dir string) error {
	// Whole or not at all: a cut-off file would lose all of them.
	return fsutil.WriteFile(path, s.Format(dir), 0o600)
}

// Format renders s as Parse reads it: TOML, the header first, then the
// keys the user sets (setup), then those vmchamp keeps itself
// (managedKeys) under a comment of their own.
func (s *Settings) Format(dir string) []byte {
	var b, managed bytes.Buffer
	b.WriteString(Header(dir))
	for _, kv := range s.pairs() {
		if sizeKeys[kv[0]] && !s.Sizes().Has(kv[0]) || !s.OnEngine() && engineKeys[kv[0]] {
			continue
		}
		if managedKeys[kv[0]] && kv[1] == "" {
			continue // not recorded yet
		}
		if kv[0] == "balloon" && s.Balloon {
			continue // hidden: only its opt-out is written
		}
		if kv[0] == "sudo" && !s.NoSudo {
			continue // the same
		}
		if (kv[0] == "arch" || kv[0] == "mounts" || kv[0] == "devices" || kv[0] == "auth" || kv[0] == "ssh_keys" || kv[0] == "gpu") && kv[1] == "" || kv[0] == "gpu_memory" && kv[1] == "0" {
			continue // none
		}
		if kv[0] == "clipboard" && s.Clipboard == ClipboardYes || kv[0] == "notify" && !s.NoNotify {
			continue // the same
		}
		w := &b
		if managedKeys[kv[0]] {
			w = &managed
		}
		fmt.Fprintf(w, "%s = %s\n", kv[0], tomlkv.Format(keyKinds[kv[0]], kv[1]))
	}
	if managed.Len() > 0 {
		b.WriteString("\n" + managedComment + "\n")
		b.Write(managed.Bytes())
	}
	return b.Bytes()
}

// managedComment heads the keys vmchamp keeps itself (managedKeys).
const managedComment = "# managed by vmchamp"

// Header is the first line of the settings of the project in dir (a
// comment, for whoever opens the file; vmchamp reads the dir from it:
// rm --leftovers, setup's taken names).
func Header(dir string) string {
	// A dir name may hold a newline (an archive unpacked): it would make
	// lines of its own here. Control chars become "?".
	dir = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, dir)
	return fmt.Sprintf("# vmchamp setup for %s; change it with: vmchamp setup\n", dir)
}

// Rekeyed is the settings file b for the project now in dir (move, fork):
// the Header names dir, and a missing name key becomes name so the machine
// keeps its name. The rest stays byte for byte (Parse checks it later).
func Rekeyed(b []byte, dir, name string) []byte {
	text := string(b)
	if first, rest, _ := strings.Cut(text, "\n"); strings.HasPrefix(first, "# vmchamp setup for ") {
		text = rest
	}
	out := Header(dir)
	if tomlkv.Line([]byte(text), "name") == 0 && name != "" {
		out += "name = " + tomlkv.Quote(name) + "\n"
	}
	return []byte(out + text)
}

// droppedKeys are keys of older settings files that Parse skips without a
// word: ssh_agent (forward the host's whole agent) is gone, auth = ["ssh"]
// with chosen keys took its place. The next save leaves the line out.
var droppedKeys = map[string]bool{"ssh_agent": true}

// unknownKey is Parse's error for a key it does not know.
func unknownKey() error {
	var known []string
	for _, kv := range (&Settings{}).pairs() {
		known = append(known, kv[0])
	}
	return fmt.Errorf("unknown key (known: %s): written by a newer vmchamp? this is %s: install the newer one, else remove the line",
		strings.Join(known, ", "), version.String())
}

// sizeKeys are the keys of the size settings (engine.SizeCPUs, ...):
// the settings of a backend without one (Caps.Sizes; a container has
// none) neither save nor read it.
var sizeKeys = map[string]bool{engine.SizeCPUs: true, engine.SizeMemory: true, engine.SizeDisk: true, engine.SizeNested: true, engine.SizeBalloon: true}

// engineKeys are the keys of what applies only to a container: the
// engine it is on.
var engineKeys = map[string]bool{"engine": true, "engine_host": true}

// managedKeys are the keys vmchamp keeps itself, not setup: the file
// has them last, under managedComment; setup KEY=VALUE refuses them.
var managedKeys = map[string]bool{"engine": true, "engine_host": true, "clone_id": true, "template": true}

// keyKinds are the TOML types of the keys' values.
var keyKinds = map[string]tomlkv.Kind{
	"name": tomlkv.String, "distro": tomlkv.String, "arch": tomlkv.String, "backend": tomlkv.String,
	"engine": tomlkv.String, "engine_host": tomlkv.String,
	"cpus": tomlkv.Int, "memory": tomlkv.Int, "disk": tomlkv.Int,
	"nested": tomlkv.Bool, "balloon": tomlkv.Bool, "network": tomlkv.String,
	"features": tomlkv.List, "mounts": tomlkv.List, "devices": tomlkv.List, "gpu": tomlkv.String, "gpu_memory": tomlkv.Int, "clone": tomlkv.Bool,
	"clone_id": tomlkv.String, "sudo": tomlkv.Bool, "clipboard": tomlkv.String, "notify": tomlkv.String,
	"auth": tomlkv.List, "ssh_keys": tomlkv.List,
	"git_name": tomlkv.String, "git_email": tomlkv.String,
	"template": tomlkv.String,
}

func (s *Settings) pairs() [][2]string {
	return [][2]string{
		{"name", s.Name},
		{"distro", s.Linux().Name},
		{"backend", s.Backend},
		{"engine", s.Engine},
		{"engine_host", s.EngineHost},
		{"arch", s.Arch},
		{"cpus", strconv.Itoa(s.CPUs)},
		{"memory", strconv.Itoa(s.MemMiB)},
		{"disk", strconv.Itoa(s.DiskGiB)},
		{"nested", strconv.FormatBool(s.Nested)},
		{"balloon", strconv.FormatBool(s.Balloon)},
		{"network", s.Network},
		{"features", s.Features},
		{"mounts", s.Mounts},
		{"devices", s.Devices},
		{"gpu", s.GPU},
		{"gpu_memory", strconv.Itoa(s.GPUMemMiB)},
		{"clone", strconv.FormatBool(s.Clone)},
		{"clone_id", s.CloneID},
		{"sudo", strconv.FormatBool(!s.NoSudo)},
		{"clipboard", s.Clipboard.String()},
		{"notify", yesNo(!s.NoNotify)},
		{"auth", strings.Join(s.Auth, ",")},
		{"ssh_keys", strings.Join(s.SSHKeys, ",")},
		{"git_name", s.GitName},
		{"git_email", s.GitEmail},
		{"template", s.Template},
	}
}

// canVM tells whether VMs (Caps.Kind KindVM) run here (engine.CanQEMU); a var
// for tests.
var canVM = engine.CanQEMU

// noGPU says what this host lacks for gpu native (engine.NoGPUReason), ""
// if nothing; a var for tests.
var noGPU = engine.NoGPUReason

// Parse reads a settings file: TOML, top-level keys typed as keyKinds says.
// An unknown key is refused: a newer vmchamp may have written it, and an
// older one must not drop it. Missing keys are zero; size keys the backend
// does not take are not checked. backend vm is refused where it cannot run
// (canVM), gpu native where the host has no GPU for it (noGPU). Errors
// name the key and its line.
func Parse(b []byte) (*Settings, error) {
	m, err := tomlkv.Decode(b)
	if err != nil {
		return nil, err
	}
	// balloon: on unless it says otherwise.
	s := &Settings{Balloon: true}
	// Size key errors wait: the backend, maybe on a later line, says
	// whether they count.
	type sizeErr struct {
		key string
		err error
	}
	var sizeErrs []sizeErr
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, c string) int { return cmp.Compare(tomlkv.Line(b, a), tomlkv.Line(b, c)) })
	for _, k := range keys {
		var err error
		if droppedKeys[k] {
			continue
		}
		if kind, ok := keyKinds[k]; !ok {
			err = unknownKey()
		} else {
			var v string
			if v, err = tomlkv.Text(kind, m[k]); err == nil {
				err = s.setText(k, v)
			}
		}
		switch {
		case err != nil && sizeKeys[k]:
			sizeErrs = append(sizeErrs, sizeErr{k, keyError(b, k, err)})
		case err != nil:
			return nil, keyError(b, k, err)
		}
	}
	if s.Backend == "" {
		return nil, errors.New("backend is missing")
	}
	// vsock true: all modes; start says what the host lacks for one.
	nets := engine.CapsOf(s.Backend).Networks(true)
	ns := strings.Join(nets, ", ")
	switch {
	case s.Network == "":
		s.Network = engine.DefaultNetwork(s.Backend)
	case !slices.Contains(nets, s.Network):
		return nil, keyError(b, "network", fmt.Errorf("%q is not a network on %s: %s", s.Network, s.Backend, ns))
	}
	if !s.OnEngine() {
		s.Engine, s.EngineHost = "", ""
	}
	if s.GPU != "" && engine.CapsOf(s.Backend).Kind != engine.KindVM {
		return nil, keyError(b, "gpu", fmt.Errorf("only with backend %s, %s is a container", engine.BackendVM, s.Backend))
	}
	if s.GPU == engine.GPUNative {
		if why := noGPU(); why != "" {
			return nil, keyError(b, "gpu", fmt.Errorf("%s is not available on this host (%s)", s.GPU, why))
		}
	}
	if s.GPUMemMiB > 0 && s.GPU == "" {
		return nil, keyError(b, "gpu_memory", errors.New("only with gpu = \"native\""))
	}
	if err := s.ArchMisfit(); err != nil {
		return nil, keyError(b, "arch", err)
	}
	sz := s.Sizes()
	for k := range sizeKeys {
		if !sz.Has(k) {
			s.setZero(k)
		}
	}
	for _, e := range sizeErrs {
		if sz.Has(e.key) {
			return nil, e.err
		}
	}
	var missing []string
	if sz.Has(engine.SizeCPUs) && s.CPUs == 0 {
		missing = append(missing, "cpus")
	}
	if sz.Has(engine.SizeMemory) && s.MemMiB == 0 {
		missing = append(missing, "memory")
	}
	switch len(missing) {
	case 1:
		return nil, errors.New(missing[0] + " is missing")
	case 2:
		return nil, errors.New("cpus and memory are missing")
	}
	if sz.Has(engine.SizeDisk) && s.DiskGiB == 0 {
		s.DiskGiB = DefaultDiskGiB
	}
	return s, nil
}

// Peek is the value of key in the settings file b as text (tomlkv.Text:
// a list by commas), "" if it has none: for one key of settings that
// may not load (a backend not here, say). Of a file that is no TOML
// (a line broken by hand) it reads key's line alone.
func Peek(b []byte, key string) string {
	m, err := tomlkv.Decode(b)
	if err != nil {
		n := tomlkv.Line(b, key)
		if n == 0 {
			return ""
		}
		if m, err = tomlkv.Decode([]byte(tomlkv.Lines(b)[n-1])); err != nil {
			return ""
		}
	}
	v, _ := tomlkv.Text(keyKinds[key], m[key])
	return v
}

// keyError is err of key k in the settings file b, with its line.
func keyError(b []byte, k string, err error) error {
	if n := tomlkv.Line(b, k); n > 0 {
		return fmt.Errorf("line %d: %s: %v", n, k, err)
	}
	return fmt.Errorf("%s: %v", k, err)
}

// setText sets the key k of s to v, the file's value as text
// (tomlkv.Text), checked as Parse checks it; network only later, with
// the backend.
func (s *Settings) setText(k, v string) (err error) {
	switch k {
	case "name":
		if v != "" && !project.ValidName(v) {
			err = fmt.Errorf("%q is not a valid name", v)
		}
		s.Name = v
	case "distro":
		if d := plan.DistroByName(v); d == nil {
			err = fmt.Errorf("%q is not a known Linux", v)
		} else if e := d.ArchError(runtime.GOARCH); e != nil {
			err = e
		}
		s.Distro = v
	case "arch":
		s.Arch, err = parseArch(v)
		if err != nil {
			s.Arch = v
		}
	case "backend":
		switch {
		case !slices.Contains(engine.Backends, v):
			err = fmt.Errorf("%q is not a backend: %s", v, strings.Join(engine.Backends, ", "))
		case engine.CapsOf(v).Kind == engine.KindVM && !canVM():
			err = fmt.Errorf("%s is not available on this host (%s)", v, engine.NoVMsReason())
		}
		s.Backend = v
	case "engine":
		if v != "" && v != engine.KindDocker && v != engine.KindPodman {
			err = fmt.Errorf("%q is not an engine: %s or %s", v, engine.KindDocker, engine.KindPodman)
		}
		s.Engine = v
	case "engine_host":
		if v != "" && !strings.HasPrefix(v, "unix:///") && !strings.HasPrefix(v, "tcp://") {
			err = fmt.Errorf("%q is not a unix:/// or tcp:// address", v)
		}
		s.EngineHost = v
	case "cpus":
		s.CPUs, err = positive(v, "")
	case "disk":
		s.DiskGiB, err = positive(v, "GiB")
	case "memory":
		s.MemMiB, err = positive(v, "MiB")
	case "nested":
		s.Nested, err = parseBool(v)
	case "balloon":
		s.Balloon, err = parseBool(v)
	case "network":
		s.Network = v // checked against the backend's by Parse
	case "features":
		var fs []string
		fs, err = ParseFeatures(v)
		s.Features = strings.Join(fs, ",")
	case "mounts":
		var es []mounts.Entry
		es, err = mounts.ParseList(v)
		s.Mounts = mounts.FormatList(es)
	case "devices":
		var ds []usb.Spec
		ds, err = usb.ParseList(v)
		s.Devices = usb.FormatList(ds)
	case "gpu":
		s.GPU, err = engine.ParseGPU(v)
	case "gpu_memory":
		s.GPUMemMiB, err = positive(v, "MiB")
	case "clone":
		s.Clone, err = parseBool(v)
	case "clone_id":
		if v != "" && !ValidCloneID(v) {
			err = fmt.Errorf("%q is not 8 hex digits", v)
		}
		s.CloneID = v
	case "sudo":
		var sudo bool
		sudo, err = parseBool(v)
		s.NoSudo = !sudo
	case "clipboard":
		s.Clipboard, err = ParseClipboard(v)
	case "notify":
		var on bool
		on, err = ParseNotify(v)
		s.NoNotify = !on
	case "auth":
		s.Auth, err = ParseAuth(v)
	case "ssh_keys":
		s.SSHKeys, err = ParseSSHKeys(v)
	case "git_name":
		s.GitName = v
	case "git_email":
		s.GitEmail = v
	case "template":
		if v != "" && !project.ValidName(v) {
			err = fmt.Errorf("%q is not a template's name", v)
		}
		s.Template = v
	default:
		err = unknownKey()
	}
	return err
}

// setZero sets s's size setting k (sizeKeys) to its zero value.
func (s *Settings) setZero(k string) {
	switch k {
	case engine.SizeCPUs:
		s.CPUs = 0
	case engine.SizeMemory:
		s.MemMiB = 0
	case engine.SizeDisk:
		s.DiskGiB = 0
	case engine.SizeNested:
		s.Nested = false
	case engine.SizeBalloon:
		s.Balloon = false
	}
}

// Clipboard is what vmchamp-copy in the machine may do with the host's
// clipboard; the zero value is the default, ClipboardYes.
type Clipboard int

const (
	ClipboardYes   Clipboard = iota // set it, a desktop notification tells each time
	ClipboardQuiet                  // set it without a notification
	ClipboardNo                     // refused
)

// Clipboards are the values of the setting clipboard, from no to yes:
// the order the form's ←→ go.
var Clipboards = []Clipboard{ClipboardNo, ClipboardQuiet, ClipboardYes}

// String is c as the settings file and setup name it.
func (c Clipboard) String() string {
	switch c {
	case ClipboardQuiet:
		return "quiet"
	case ClipboardNo:
		return "no"
	}
	return "yes"
}

// ParseClipboard reads a value of the setting clipboard: yes, quiet or no.
func ParseClipboard(v string) (Clipboard, error) {
	for _, c := range Clipboards {
		if v == c.String() {
			return c, nil
		}
	}
	return ClipboardYes, fmt.Errorf("%q is not yes, quiet or no", v)
}

// AuthTools are the values of the setting auth: the tools vmchamp auth
// hands on: claude and codex their login, ssh chosen keys of vmchamp's own
// ssh agent.
var AuthTools = []string{"claude", "codex", "ssh"}

// ParseAuth reads a value of the setting auth: tools of AuthTools by
// commas, none for none; sorted, each once.
func ParseAuth(v string) ([]string, error) {
	var ts []string
	for _, n := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		if n == "none" {
			continue
		}
		if !slices.Contains(AuthTools, n) {
			return nil, fmt.Errorf("%.40q is not a tool of vmchamp auth: %s (or none)", n, strings.Join(AuthTools, ", "))
		}
		ts = append(ts, n)
	}
	slices.Sort(ts)
	return slices.Compact(ts), nil
}

// SSHKey is one entry of the setting ssh_keys: a key's name and whether
// each use asks first.
type SSHKey struct {
	Name    string
	Confirm bool
}

// String is the entry as the setting has it: NAME or NAME:confirm.
func (k SSHKey) String() string {
	if k.Confirm {
		return k.Name + ":confirm"
	}
	return k.Name
}

// MaxSSHKeyName is the longest name of a key of vmchamp auth ssh.
const MaxSSHKeyName = 32

// CheckSSHKeyName refuses a name that is not 1 to MaxSSHKeyName of a-z,
// 0-9, - and _, starting with a letter or digit.
func CheckSSHKeyName(n string) error {
	if n == "" || len(n) > MaxSSHKeyName {
		return fmt.Errorf("%.40q: a key's name is 1 to %d characters", n, MaxSSHKeyName)
	}
	for i, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return fmt.Errorf("%.40q: a key's name has only a-z, 0-9, - and _", n)
		}
	}
	return nil
}

// ParseSSHKeys reads a value of the setting ssh_keys: NAME or
// NAME:confirm by commas, none for none; sorted by name, each name once
// (with :confirm if any of its entries has it).
func ParseSSHKeys(v string) ([]string, error) {
	var ks []SSHKey
	for _, e := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		if e == "none" {
			continue
		}
		n, opt, has := strings.Cut(e, ":")
		if err := CheckSSHKeyName(n); err != nil {
			return nil, err
		}
		if has && opt != "confirm" {
			return nil, fmt.Errorf("%.40q: after a key's name only :confirm", e)
		}
		if i := slices.IndexFunc(ks, func(k SSHKey) bool { return k.Name == n }); i >= 0 {
			ks[i].Confirm = ks[i].Confirm || has
			continue
		}
		ks = append(ks, SSHKey{n, has})
	}
	return sshKeyStrings(ks), nil
}

// sshKeyStrings are ks sorted by name, as SSHKeys has them (nil for none).
func sshKeyStrings(ks []SSHKey) []string {
	ks = slices.Clone(ks)
	slices.SortFunc(ks, func(a, b SSHKey) int { return cmp.Compare(a.Name, b.Name) })
	var out []string
	for _, k := range ks {
		out = append(out, k.String())
	}
	return out
}

// Keys are the entries of SSHKeys.
func (s *Settings) Keys() []SSHKey {
	var ks []SSHKey
	for _, e := range s.SSHKeys {
		n, opt, _ := strings.Cut(e, ":")
		ks = append(ks, SSHKey{n, opt == "confirm"})
	}
	return ks
}

// SetSSHKey puts k into SSHKeys, replacing an entry of its name.
func (s *Settings) SetSSHKey(k SSHKey) {
	ks := slices.DeleteFunc(s.Keys(), func(o SSHKey) bool { return o.Name == k.Name })
	s.SSHKeys = sshKeyStrings(append(ks, k))
}

// DropSSHKey takes key name out of SSHKeys; false if it was not there.
func (s *Settings) DropSSHKey(name string) bool {
	ks := s.Keys()
	n := len(ks)
	ks = slices.DeleteFunc(ks, func(o SSHKey) bool { return o.Name == name })
	s.SSHKeys = sshKeyStrings(ks)
	return len(ks) != n
}

// Equal tells whether s and o are the same settings (Auth by its tools,
// nil or empty alike).
func (s Settings) Equal(o Settings) bool {
	if !slices.Equal(s.Auth, o.Auth) {
		return false
	}
	if !slices.Equal(s.SSHKeys, o.SSHKeys) {
		return false
	}
	s.Auth, o.Auth = nil, nil
	s.SSHKeys, o.SSHKeys = nil, nil
	return reflect.DeepEqual(s, o)
}

// AuthClaude tells whether the machine gets the login of vmchamp auth
// claude (auth = claude).
func (s *Settings) AuthClaude() bool { return slices.Contains(s.Auth, "claude") }

// AuthCodex tells whether the machine gets the login of vmchamp auth codex
// (auth = codex).
func (s *Settings) AuthCodex() bool { return slices.Contains(s.Auth, "codex") }

// AuthSSH tells whether the machine gets its keys of vmchamp's own ssh
// agent (auth = ssh, SSHKeys).
func (s *Settings) AuthSSH() bool { return slices.Contains(s.Auth, "ssh") }

// ParseNotify reads a value of the setting notify: yes or no.
func ParseNotify(v string) (bool, error) {
	switch v {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	}
	return true, fmt.Errorf("%q is not yes or no", v)
}

// FeatureNames are s's Features, by name.
func (s *Settings) FeatureNames() []string {
	if s.Features == "" {
		return nil
	}
	return strings.Split(s.Features, ",")
}

// NoSudoConflict says why s's features cannot be, nil if they can: with
// sudo no, none may put the user in a group (groups names a feature's):
// docker's is root by its socket, others are too (lxd, disk), and the
// user's own features may name any. podman is rootless, without one.
func (s *Settings) NoSudoConflict(groups func(feature string) []string) error {
	if !s.NoSudo {
		return nil
	}
	for _, n := range s.FeatureNames() {
		if g := groups(n); len(g) > 0 {
			return fmt.Errorf("feature %s does not go with sudo no: group %s can become root (podman needs no group)", n, strings.Join(g, ", "))
		}
	}
	return nil
}

// DistroMisfit says why s's Linux cannot be on s's backend here
// (plan.Distro.VMError), nil if it can.
func (s *Settings) DistroMisfit() error { return s.distroMisfit(hostOS, hostArch) }

// hostOS and hostArch are runtime.GOOS and GOARCH; vars for tests.
var hostOS, hostArch = runtime.GOOS, runtime.GOARCH

// distroMisfitNote is DistroMisfit in a few words for the form, "" if
// none: what works instead (the full why is in the KEY=VALUE error).
func (s *Settings) distroMisfitNote() string {
	if s.DistroMisfit() != nil {
		return "container only here"
	}
	return ""
}

func (s *Settings) distroMisfit(goos, arch string) error {
	if engine.CapsOf(s.Backend).Kind != engine.KindVM {
		return nil
	}
	return s.Linux().VMError(goos, arch)
}

// FeatureMisfit says why one of s's features cannot be on a machine of
// s's backend, Linux, nested and features (guest.Requires), nil if all
// can: docker, say, is vm only; podman does not go with docker on
// alma8; vmchamp needs docker or podman, or nested. of looks a
// feature's up (missing ones: nothing; start says so elsewhere).
func (s *Settings) FeatureMisfit(of guest.Lookup) error {
	m := s.Machine()
	for _, n := range s.FeatureNames() {
		r, _ := of(n)
		if why := r.Possible(m, of); why != "" {
			if on, ok := strings.CutPrefix(why, "not on "); ok {
				// Its own unfit, "not on alma10: …": says where already.
				return fmt.Errorf("feature %s does not go on %s", n, on)
			}
			return fmt.Errorf("feature %s does not fit a %s with %s: %s", n, s.Backend, m.Distro, why)
		}
		if why := r.Clash(m); why != "" {
			// "not with docker on alma8: …": its why says the way out.
			return fmt.Errorf("feature %s does not go %s", n, strings.TrimPrefix(why, "not "))
		}
		if why := r.Missing(m, of); why != "" {
			return fmt.Errorf("feature %s %s", n, why)
		}
	}
	return nil
}

// NestedContainersMisfit says why a feature of s for rootless containers
// (needs user namespaces and setuid helpers, guest.Requires) cannot work in
// s's container machine, nil if it can or s is not on an engine: on a
// rootless Podman engine (ec) the machine's user namespace has no ids left
// to map. (alma8's runc/crun cannot either; the podman feature's requires
// says so.)
func (s *Settings) NestedContainersMisfit(of guest.Lookup, ec engine.EngineCaps) error {
	if !s.OnEngine() {
		return nil
	}
	for _, n := range s.FeatureNames() {
		r, _ := of(n)
		if why := nestedContainersWhy(s.Backend, r, ec); why != "" {
			return fmt.Errorf("feature %s does not fit %s", n, why)
		}
	}
	return nil
}

// nestedContainersWhy is NestedContainersMisfit's reason for one feature's
// requires r, "" if none; setup's form shows it as start would refuse it.
func nestedContainersWhy(backend string, r *guest.Requires, ec engine.EngineCaps) string {
	if !engine.CapsOf(backend).HostEngine || !ec.RootlessPodman() || r == nil || !r.UserNS || !r.Setuid {
		return ""
	}
	return "a container on rootless Podman: containers in it need subordinate ids it does not have; take backend vm or Docker"
}

// Machine is what features' requires are checked against: s's
// backend, Linux (the default without one), nested (a vm's) and
// features.
func (s *Settings) Machine() guest.Machine {
	m := MachineOf(s.Backend, s.Linux().Name)
	m.Nested, m.Features = s.Nested && m.CanKVM, s.FeatureNames()
	m.GPU = s.GPU == engine.GPUNative
	return m
}

// MachineOf is what features' requires are checked against of a machine
// of backend with the Linux distro, whatever its features and nested
// (guest.Requires.Possible): its kind, and whether it can have /dev/kvm
// (its backend has nested).
func MachineOf(backend, distro string) guest.Machine {
	c := engine.CapsOf(backend)
	return guest.Machine{Kind: c.Kind.String(), Distro: distro, CanKVM: c.Sizes.Has(engine.SizeNested)}
}

// DeviceSpecs are s.Devices' entries (checked by Parse).
func (s *Settings) DeviceSpecs() []usb.Spec {
	ds, _ := usb.ParseList(s.Devices)
	return ds
}

// MountEntries are s.Mounts' entries (checked by Parse).
func (s *Settings) MountEntries() []mounts.Entry {
	es, _ := mounts.ParseList(s.Mounts)
	return es
}

// ParseFeatures reads a features= value: names by commas (or spaces),
// sorted, each once; "" or "none" is none. A name is checked for its
// characters only: whether there is such a feature, start says.
func ParseFeatures(v string) ([]string, error) {
	var fs []string
	for _, n := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		if n == "none" {
			continue
		}
		if !guest.ValidName(n) {
			return nil, fmt.Errorf("%q is not a feature name (lower case letters, digits, . _ + -)", n)
		}
		fs = append(fs, n)
	}
	slices.Sort(fs)
	return slices.Compact(fs), nil
}

// ValidCloneID tells whether id can be a CloneID: 8 lowercase hex
// digits, as NewCloneID makes them.
func ValidCloneID(id string) bool {
	if len(id) != 8 {
		return false
	}
	for _, c := range id {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// NewCloneID returns a random CloneID.
func NewCloneID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// positive reads v, a whole number of unit ("" for a count) above 0.
func positive(v, unit string) (int, error) {
	n, err := strconv.Atoi(v)
	switch {
	case err != nil && unit != "":
		return 0, fmt.Errorf("%q is not a number of %s", v, unit)
	case err != nil:
		return 0, fmt.Errorf("%q is not a number", v)
	case n <= 0:
		return 0, fmt.Errorf("%d is less than 1", n)
	}
	return n, nil
}

func parseBool(v string) (bool, error) {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%q is not true or false", v)
	}
	return b, nil
}
