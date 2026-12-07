// Package settings holds what vmchamp setup asks for a project: the VM's
// resources and permissions, whether the machine takes over the host's git
// identity and whether ssh forwards the agent. They are kept per project on
// the host (project.SettingsFile), as key=value lines. Timezone and locale
// are always the host's, neither asked nor kept.
package settings

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

type Settings struct {
	// Name is the machine's name (VM and ssh alias); "" is the project's
	// directory name. Asked by vmchamp's setup, not by Ask.
	Name string
	// CPUs and MemMiB are the VM's size; a container (docker) has none of
	// its own and takes what the host has. They, DiskGiB and Nested
	// apply only to a VM: a container's settings neither save nor read
	// them (zero after Parse).
	CPUs   int
	MemMiB int
	Nested bool // the VM can run its own VMs (/dev/kvm)
	// Balloon: the VM gives the memory it frees back to the host (free
	// page reporting) and its idle page cache (vmchamp internal reclaimd). On
	// unless the settings say balloon=false.
	Balloon bool
	// Network is what the machine reaches, one of engine.Networks of its
	// Backend: engine.NetAll (the internet, the LAN and the host's
	// loopback), NetInternet (the internet only), NetFiltered (only the
	// what the project's network rules allow, which netd decides) or
	// NetClosed (nothing at all).
	Network  string
	SSHAgent bool // ssh forwards the host's agent into the VM
	// Clone: /work is a git repo of the machine's own, in its home,
	// not the project directory; git push vmchamp and vmchamp pull
	// carry commits between them, so the machine cannot write to the
	// project's .git (hooks, config), which git on the host runs.
	Clone bool
	// CloneID names the branches vmchamp pull fetches the machine's
	// repo into (<name>-<id>/<branch>): random, made by the first pull,
	// so a new repo (rm removes it with the settings) gets new branches.
	CloneID string
	// NoSudo: the machine's user gets no sudo, nor any other way to
	// root (sudo=false; the default is sudo). Packages then come from
	// Features, installed as root; root is the host's
	// only (ssh NAME.root). Changing it is a new machine: one that had
	// sudo may hold whatever root left there.
	NoSudo bool
	// Clipboard is whether vmchamp-copy in the machine may set the
	// host's clipboard: yes (the default, a desktop notification tells
	// each copy), quiet (without one) or no. The bridge reads it at
	// each copy: no new machine.
	Clipboard Clipboard
	// DiskGiB is the size of the VM's storage disk: the image, what
	// changes on its root (packages) and
	// guest-only volumes such as Docker's data.
	DiskGiB int

	// Features are what the layer build installs into the machine
	// (guest's features: the built-in ones and the user's own), their names sorted, by commas ("" none; FeatureNames): from
	// a cached layer shared by every project with the same base and
	// features. Changing them is a new machine.
	Features string

	// Distro is the plan.Distro's Name the machine runs; "" is the
	// first of plan.Distros (settings from before there was a choice).
	Distro string

	// Backend is what runs the machine, one of engine.Backends. A container
	// (docker) has no disk of its own size and no nested VMs: DiskGiB and
	// Nested do not apply to it.
	Backend string
	// Engine and EngineHost are the container engine a container's
	// machine is on (engine.KindDocker or KindPodman) and its socket
	// (unix://…, tcp://…): recorded by setup or when start makes the
	// machine; every command then uses that engine, whatever DOCKER_HOST
	// says. "": not recorded yet (the engine DOCKER_HOST or the first
	// default socket names). Only a container's: a VM's settings
	// neither save nor read them.
	Engine, EngineHost string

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
	return plan.Host{GitName: s.GitName, GitEmail: s.GitEmail, Timezone: s.Timezone, Locale: s.Locale}
}

// Container tells whether the machine is a container (the docker
// backend), not a VM.
func (s *Settings) Container() bool { return s.Backend == engine.BackendDocker }

// OnEngine tells whether the machine is a container of a container
// engine (Caps.HostEngine), which the settings' engine keys record.
func (s *Settings) OnEngine() bool { return engine.CapsOf(s.Backend).HostEngine }

// VM is what of s the backend fixes when it creates the machine, named
// and valued like engine.SettingLabel records it (memory in MiB): changing
// it means a new machine, from the same image. A container has only what
// applies to it: no size, it takes what the host has.
func (s *Settings) VM() map[string]string {
	if s.Container() {
		return map[string]string{
			"network":  s.Network,
			"clone":    strconv.FormatBool(s.Clone),
			"persist":  "true",
			"sudo":     strconv.FormatBool(!s.NoSudo),
			"features": s.Features,
		}
	}
	return map[string]string{
		"features": s.Features,
		"cpus":     strconv.Itoa(s.CPUs),
		"memory":   strconv.Itoa(s.MemMiB),
		"disk":     strconv.Itoa(s.DiskGiB),
		"nested":   strconv.FormatBool(s.Nested),
		"balloon":  strconv.FormatBool(s.Balloon),
		"network":  s.Network,
		"clone":    strconv.FormatBool(s.Clone),
		"persist":  "true", // the home is always on the host
		"sudo":     strconv.FormatBool(!s.NoSudo),
	}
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

// Format renders s as Parse reads it.
func (s *Settings) Format(dir string) []byte {
	var b bytes.Buffer
	// A dir name may hold a newline (an archive unpacked): it would make
	// lines of its own here. Control chars become "?".
	dir = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, dir)
	fmt.Fprintf(&b, "# vmchamp setup for %s; change it with: vmchamp setup\n", dir)
	for _, kv := range s.pairs() {
		if s.Container() && vmKeys[kv[0]] || !s.OnEngine() && engineKeys[kv[0]] {
			continue
		}
		if engineKeys[kv[0]] && kv[1] == "" {
			continue // not recorded yet
		}
		if kv[0] == "balloon" && s.Balloon {
			continue // hidden: only its opt-out is written
		}
		if kv[0] == "sudo" && !s.NoSudo {
			continue // the same
		}
		if kv[0] == "clipboard" && s.Clipboard == ClipboardYes {
			continue // the same
		}
		fmt.Fprintf(&b, "%s=%s\n", kv[0], kv[1])
	}
	return b.Bytes()
}

// unknownKey is Parse's error for a key it does not know.
func unknownKey() error {
	var known []string
	for _, kv := range (&Settings{}).pairs() {
		known = append(known, kv[0])
	}
	return fmt.Errorf("unknown key (known: %s): written by a newer vmchamp? this is %s: install the newer one, else remove the line",
		strings.Join(known, ", "), version.String())
}

// vmKeys are the keys of what applies only to a VM: a container's
// settings neither save nor read them.
var vmKeys = map[string]bool{"cpus": true, "memory": true, "disk": true, "nested": true, "balloon": true}

// engineKeys are the keys of what applies only to a container: the
// engine it is on.
var engineKeys = map[string]bool{"engine": true, "engine_host": true}

func (s *Settings) pairs() [][2]string {
	return [][2]string{
		{"name", s.Name},
		{"distro", s.Linux().Name},
		{"backend", s.Backend},
		{"engine", s.Engine},
		{"engine_host", s.EngineHost},
		{"cpus", strconv.Itoa(s.CPUs)},
		{"memory", strconv.Itoa(s.MemMiB)},
		{"disk", strconv.Itoa(s.DiskGiB)},
		{"nested", strconv.FormatBool(s.Nested)},
		{"balloon", strconv.FormatBool(s.Balloon)},
		{"network", s.Network},
		{"features", s.Features},
		{"ssh_agent", strconv.FormatBool(s.SSHAgent)},
		{"clone", strconv.FormatBool(s.Clone)},
		{"clone_id", s.CloneID},
		{"sudo", strconv.FormatBool(!s.NoSudo)},
		{"clipboard", s.Clipboard.String()},
		{"git_name", s.GitName},
		{"git_email", s.GitEmail},
	}
}

// canVM tells whether VMs (Caps.Kind KindVM) run here (engine.CanQEMU); a var
// for tests.
var canVM = engine.CanQEMU

// Parse reads key=value lines; # starts a comment line. An unknown key
// is refused (unknownKey): a newer vmchamp may have written it, which an
// older one must not drop. Missing ones are zero;
// for a container the VM's keys (vmKeys) are not checked either. backend
// vm is refused where it does not run (canVM), saying why.
func Parse(b []byte) (*Settings, error) {
	// balloon: on unless it says otherwise.
	s := &Settings{Balloon: true}
	netLine := 0
	// vmErr is the first error in what applies only to a VM (vmKeys):
	// the backend, maybe on a later line, says whether it counts.
	var vmErr error
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: want key=value", n)
		}
		var err error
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
			s.Network, netLine = v, n // checked against the backend's below
		case "features":
			var fs []string
			fs, err = ParseFeatures(v)
			s.Features = strings.Join(fs, ",")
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
		case "ssh_agent":
			s.SSHAgent, err = parseBool(v)
		case "git_name":
			s.GitName = v
		case "git_email":
			s.GitEmail = v
		default:
			err = unknownKey()
		}
		switch {
		case err != nil && vmKeys[k]:
			if vmErr == nil {
				vmErr = fmt.Errorf("line %d: %s: %v", n, k, err)
			}
		case err != nil:
			return nil, fmt.Errorf("line %d: %s: %v", n, k, err)
		}
	}
	if s.Backend == "" {
		return nil, errors.New("backend is missing")
	}
	nets := engine.CapsOf(s.Backend).Networks(true)
	ns := strings.Join(nets, ", ")
	switch {
	case s.Network == "":
		s.Network = engine.DefaultNetwork(s.Backend)
	case !slices.Contains(nets, s.Network):
		// vsock true: start says what the host lacks for a mode.
		return nil, fmt.Errorf("line %d: network: %q is not a network on %s: %s", netLine, s.Network, s.Backend, ns)
	}
	if !s.OnEngine() {
		s.Engine, s.EngineHost = "", ""
	}
	if s.Container() {
		// What applies only to a VM is not a container's.
		s.CPUs, s.MemMiB, s.DiskGiB, s.Nested, s.Balloon = 0, 0, 0, false, false
		return s, sc.Err()
	}
	if vmErr != nil {
		return nil, vmErr
	}
	var missing []string
	if s.CPUs == 0 {
		missing = append(missing, "cpus")
	}
	if s.MemMiB == 0 {
		missing = append(missing, "memory")
	}
	switch len(missing) {
	case 1:
		return nil, errors.New(missing[0] + " is missing")
	case 2:
		return nil, errors.New("cpus and memory are missing")
	}
	if s.DiskGiB == 0 {
		s.DiskGiB = DefaultDiskGiB // settings from before it was asked
	}
	return s, sc.Err()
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
			return fmt.Errorf("feature %s puts you in group %s, which can be root: with sudo no it cannot be on (podman is rootless); turn it or sudo off in vmchamp setup", n, strings.Join(g, ", "))
		}
	}
	return nil
}

// FeatureMisfit says why one of s's features cannot be on a machine of
// s's backend, Linux, nested and features (guest.Requires), nil if all
// can: docker, say, is vm only; vmchamp needs docker or podman, or
// nested. of looks a feature's up (missing ones: nothing; start says
// so elsewhere).
func (s *Settings) FeatureMisfit(of guest.Lookup) error {
	m := s.Machine()
	for _, n := range s.FeatureNames() {
		r, _ := of(n)
		if why := r.Possible(m.Backend, m.Distro, of); why != "" {
			return fmt.Errorf("feature %s does not fit this machine (backend %s, linux %s): %s; turn it off, or change backend or linux, in vmchamp setup", n, m.Backend, m.Distro, why)
		}
		if why := r.Missing(m, of); why != "" {
			return fmt.Errorf("feature %s %s; turn on what it needs, or turn %s off, in vmchamp setup", n, why, n)
		}
	}
	return nil
}

// NestedContainersMisfit says why a feature of s for rootless
// containers in the machine (it needs user namespaces and setuid
// helpers: podman's subordinate ids, guest.Requires) cannot work in s's
// container machine, nil if it can or s is no container of an engine
// (Caps.HostEngine): on a rootless Podman engine (ec) the machine's
// user namespace has no ids left to map. (alma8, where EL 8's runc and
// crun cannot either, says so in the podman feature's requires:
// unfit.) of looks a feature's up.
func (s *Settings) NestedContainersMisfit(of guest.Lookup, ec engine.EngineCaps) error {
	if !s.OnEngine() {
		return nil
	}
	for _, n := range s.FeatureNames() {
		r, _ := of(n)
		if why := nestedContainersWhy(s.Backend, r, ec); why != "" {
			return fmt.Errorf("feature %s does not fit %s, or turn %s off, in vmchamp setup", n, why, n)
		}
	}
	return nil
}

// nestedContainersWhy says why a feature (where it fits: r) cannot be in
// a machine of backend on the engine ec (rootless Podman), "" if it can
// (NestedContainersMisfit): setup's form and questions show it as start
// refuses it.
func nestedContainersWhy(backend string, r *guest.Requires, ec engine.EngineCaps) string {
	if !engine.CapsOf(backend).HostEngine || !ec.RootlessPodman() || r == nil || !r.UserNS || !r.Setuid {
		return ""
	}
	return "a container machine on rootless Podman: rootless containers in it would need subordinate ids its user namespace does not have; use rootful Docker or the vm backend"
}

// Machine is what features' requires are checked against: s's
// backend, Linux (the default without one), nested (a vm's) and
// features.
func (s *Settings) Machine() guest.Machine {
	return guest.Machine{Backend: s.Backend, Distro: s.Linux().Name, Nested: s.Nested && s.Backend == engine.BackendVM, Features: s.FeatureNames()}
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
