package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// vsock is not scoped by network namespaces: a container with
// NetworkMode none could still reach the host's vsock listeners. No
// machine needs it, so socket(AF_VSOCK) fails in all of them. Docker's
// default seccomp profile denies it. Podman's denies it only from
// containers/container-libs eaec878 (January 2026; Podman 5.4 allows it):
// a Podman machine gets that profile, machineSeccomp. A Docker machine
// does too (dockerSeccomp): Docker's default allows mount only to a
// container with CAP_SYS_ADMIN, which none has, and so not to the
// privileged exec of bootMounts either.
//
// New user namespaces (unshare, clone with CLONE_NEWUSER) are denied in
// a machine (EPERM; clone3 ENOSYS, so that libc falls back to clone, as
// with Docker's default) unless a feature of its needs them
// (guest.Requires.UserNS: podman, chrome): they give no rights on the
// host, but all capabilities in a new user and network namespace open
// much more of the host's kernel to attack (nf_tables, overlayfs,
// fsconfig: the way of most recent kernel exploits out of containers),
// also to a user without sudo. The machine's label UserNSLabel and
// vmchamp-info say which it has. Rootless Podman works in a machine on a
// rootful engine (Docker's, or Podman's as root), with what the base and
// Setup add for it (plan.RepairFile, plan.podmanConfFile) and
// sethostname allowed (machineSeccomp); on rootless Podman it cannot:
// the machine has only the 65536 ids of the user's range, its user's
// subordinate ones are not mapped. Strong isolation is the vm backend's:
// a kernel of its own. setup's help says so.
//
// Kernel keyrings are denied in every machine (keyctl, add_key,
// request_key: ENOSYS, the profile's default, so that runtimes in the
// machine skip the session keyring as on an old kernel): only user
// namespaces separate them, so on a rootful engine the machine user's
// keyrings are the host user's, and root's are host root's. Docker's
// default profile denies them for that reason.

// podmanSeccomp is Podman's default seccomp profile as of
// containers/container-libs dadba8bfe851 (common/pkg/seccomp/seccomp.json,
// verbatim). Update it by copying the file again; machineSeccomp is what
// machines get of it.
//
//go:embed podman-seccomp.json
var podmanSeccomp []byte

// utsCalls set the hostname and the NIS domain name.
var utsCalls = []string{"sethostname", "setdomainname"}

// machineSeccomp is the profile of a container machine: podmanSeccomp
// with sethostname and setdomainname allowed also without CAP_SYS_ADMIN
// (allowUTS), as Docker's default profile allows them, without kernel
// keyrings (denyKeyrings) and without new user namespaces (denyUserNS).
// The kernel still asks for CAP_SYS_ADMIN over the UTS namespace's owner,
// so root in the machine cannot set the machine's own hostname; a
// rootless Podman container there sets that of its own UTS namespace
// (its user namespace is the owner), which it fails to without it
// ("sethostname: Operation not permitted"). The other way, Podman's
// utsns=host, would give every such container the machine's hostname
// and refuse --hostname. machineSeccompUserNS is the same with user
// namespaces, for a machine with a feature that needs them.
var machineSeccomp, machineSeccompUserNS = func() ([]byte, []byte) {
	without, err := profileOf(podmanSeccomp, false)
	if err != nil {
		panic("the embedded seccomp profile: " + err.Error())
	}
	with, err := profileOf(podmanSeccomp, true)
	if err != nil {
		panic("the embedded seccomp profile: " + err.Error())
	}
	return without, with
}()

// seccompFor is the profile of a machine with user namespaces (userns)
// or without.
func seccompFor(userns bool) []byte {
	if userns {
		return machineSeccompUserNS
	}
	return machineSeccomp
}

// profileOf is podman, Podman's profile, as a machine gets it: allowUTS,
// denyKeyrings, and without userns denyUserNS.
func profileOf(podman []byte, userns bool) ([]byte, error) {
	p, err := decodeProfile(podman)
	if err != nil {
		return nil, err
	}
	if err := allowUTS(&p); err != nil {
		return nil, err
	}
	if err := denyKeyrings(&p); err != nil {
		return nil, err
	}
	if !userns {
		if err := denyUserNS(&p); err != nil {
			return nil, err
		}
	}
	return encodeProfile(p)
}

// seccompProfile is a seccomp profile as Podman's and Docker's JSON has
// it, its fields in their order. decodeProfile decodes it strictly: a
// field it does not know (a new upstream profile) fails, so nothing is
// lost.
type seccompProfile struct {
	DefaultAction   string          `json:"defaultAction"`
	DefaultErrnoRet json.RawMessage `json:"defaultErrnoRet,omitempty"`
	DefaultErrno    json.RawMessage `json:"defaultErrno,omitempty"`
	ArchMap         json.RawMessage `json:"archMap,omitempty"`
	Syscalls        []seccompRule   `json:"syscalls"`
}

type seccompRule struct {
	Names    []string        `json:"names"`
	Action   string          `json:"action"`
	Args     json.RawMessage `json:"args"`
	Comment  string          `json:"comment"`
	Includes seccompCond     `json:"includes"`
	Excludes seccompCond     `json:"excludes"`
	ErrnoRet json.RawMessage `json:"errnoRet,omitempty"`
	Errno    json.RawMessage `json:"errno,omitempty"`
}

type seccompCond struct {
	Caps   []string `json:"caps,omitempty"`
	Arches []string `json:"arches,omitempty"`
}

// sysAdminOnly tells whether f is CAP_SYS_ADMIN and nothing else.
func (f seccompCond) sysAdminOnly() bool {
	return len(f.Arches) == 0 && slices.Equal(f.Caps, []string{"CAP_SYS_ADMIN"})
}

func (f seccompCond) empty() bool { return len(f.Caps)+len(f.Arches) == 0 }

// decodeProfile reads a profile strictly (seccompProfile).
func decodeProfile(profile []byte) (seccompProfile, error) {
	d := json.NewDecoder(bytes.NewReader(profile))
	d.DisallowUnknownFields()
	var p seccompProfile
	err := d.Decode(&p)
	return p, err
}

// encodeProfile is p as JSON, indented with tabs.
func encodeProfile(p seccompProfile) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "\t")
	if err := e.Encode(p); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// allowUTS takes utsCalls out of the profile's rules that allow them only
// with CAP_SYS_ADMIN and deny them without, and allows them in a rule of
// their own. It fails when the profile has not exactly those two rules
// for them (a new upstream profile: look at it again).
func allowUTS(p *seccompProfile) error {
	var with, without int
	for i, r := range p.Syscalls {
		kept := slices.DeleteFunc(slices.Clone(r.Names), func(n string) bool { return slices.Contains(utsCalls, n) })
		if len(kept) == len(r.Names) {
			continue
		}
		switch {
		case len(r.Names)-len(kept) != len(utsCalls) || len(kept) == 0:
			return fmt.Errorf("a rule for %v not as expected: %v", utsCalls, r.Names)
		case r.Action == "SCMP_ACT_ALLOW" && r.Includes.sysAdminOnly() && r.Excludes.empty():
			with++
		case r.Action == "SCMP_ACT_ERRNO" && r.Excludes.sysAdminOnly() && r.Includes.empty():
			without++
		default:
			return fmt.Errorf("a rule for %v not as expected: %+v", utsCalls, r)
		}
		p.Syscalls[i].Names = kept
	}
	if with != 1 || without != 1 {
		return fmt.Errorf("%d rules allow %v with CAP_SYS_ADMIN, %d deny them without: want one each", with, utsCalls, without)
	}
	p.Syscalls = append(p.Syscalls, seccompRule{Names: utsCalls, Action: "SCMP_ACT_ALLOW", Args: json.RawMessage("[]"),
		Comment: "vmchamp: the kernel checks CAP_SYS_ADMIN over the UTS namespace's owner (rootless Podman in a machine)"})
	return nil
}

// keyringCalls are the kernel keyrings' calls.
var keyringCalls = []string{"keyctl", "add_key", "request_key"}

// enosys is the errno of the profile's default action, ENOSYS.
const enosys = "38"

// denyKeyrings takes keyringCalls out of every rule that allows them, so
// that the profile's default denies them with ENOSYS. It fails when the
// default is another, or no rule allowed keyctl (a new upstream profile:
// look at it again).
func denyKeyrings(p *seccompProfile) error {
	if p.DefaultAction != "SCMP_ACT_ERRNO" || string(p.DefaultErrnoRet) != enosys {
		return fmt.Errorf("default action %s %s, want SCMP_ACT_ERRNO %s", p.DefaultAction, p.DefaultErrnoRet, enosys)
	}
	found := false
	for i, r := range p.Syscalls {
		if r.Action != "SCMP_ACT_ALLOW" {
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(r.Names), func(n string) bool { return slices.Contains(keyringCalls, n) })
		if len(kept) == len(r.Names) {
			continue
		}
		if len(kept) == 0 {
			return fmt.Errorf("a rule only for %v: %+v", keyringCalls, r)
		}
		found = found || slices.Contains(r.Names, "keyctl")
		p.Syscalls[i].Names = kept
	}
	if !found {
		return errors.New("no rule allows keyctl")
	}
	return nil
}

// cloneNewUser is CLONE_NEWUSER.
const cloneNewUser = 0x10000000

// usernsCalls make namespaces: denyUserNS takes them out of the rule
// that allows them without conditions.
var usernsCalls = []string{"clone", "clone3", "unshare"}

// s390 are the arches where clone's flags are its second argument.
var s390 = []string{"s390", "s390x"}

// denyUserNS takes usernsCalls out of the one rule that allows them
// without conditions and allows clone and unshare again only without
// CLONE_NEWUSER (EPERM with it, as the kernel says when it may not);
// clone3, whose flags seccomp cannot see, is left to the default
// (ENOSYS: libc falls back to clone). It fails when no rule has all
// three, or another rule names one of them (a new upstream profile).
func denyUserNS(p *seccompProfile) error {
	at := -1
	for i, r := range p.Syscalls {
		n := 0
		for _, c := range usernsCalls {
			if slices.Contains(r.Names, c) {
				n++
			}
		}
		if n == 0 {
			continue
		}
		args := string(r.Args)
		if at >= 0 || n != len(usernsCalls) || r.Action != "SCMP_ACT_ALLOW" || !r.Includes.empty() || !r.Excludes.empty() ||
			args != "" && args != "[]" && args != "null" {
			return fmt.Errorf("a rule for %v not as expected: %v %s", usernsCalls, r.Names, r.Action)
		}
		at = i
	}
	if at < 0 {
		return fmt.Errorf("no rule allows %v", usernsCalls)
	}
	p.Syscalls[at].Names = slices.DeleteFunc(slices.Clone(p.Syscalls[at].Names), func(n string) bool { return slices.Contains(usernsCalls, n) })
	arg := func(index, want int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`[{"index":%d,"value":%d,"valueTwo":%d,"op":"SCMP_CMP_MASKED_EQ"}]`, index, cloneNewUser, want))
	}
	const why = "vmchamp: no new user namespaces, but for a feature that needs them"
	rules := func(name string, index int, inc, exc seccompCond) []seccompRule {
		return []seccompRule{
			{Names: []string{name}, Action: "SCMP_ACT_ALLOW", Args: arg(index, 0), Comment: why, Includes: inc, Excludes: exc},
			{Names: []string{name}, Action: "SCMP_ACT_ERRNO", Args: arg(index, cloneNewUser), Comment: why, Includes: inc, Excludes: exc,
				ErrnoRet: json.RawMessage("1"), Errno: json.RawMessage(`"EPERM"`)},
		}
	}
	p.Syscalls = slices.Concat(p.Syscalls,
		rules("unshare", 0, seccompCond{}, seccompCond{}),
		rules("clone", 0, seccompCond{}, seccompCond{Arches: s390}),
		rules("clone", 1, seccompCond{Arches: s390}, seccompCond{}))
	return nil
}

// seccompFile writes the profile of a machine with user namespaces
// (userns) or without where Podman reads it: its SecurityOpt seccomp= is
// a path on the engine's host (inline JSON only since September 2026),
// read at create. The user's cache: a local engine sees it, a Podman
// machine too, as it mounts the home.
func seccompFile(userns bool) (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	name := "podman-seccomp.json"
	if userns {
		name = "podman-seccomp-userns.json"
	}
	path, profile := filepath.Join(cache, name), seccompFor(userns)
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, profile) {
		return path, nil
	}
	return path, fsutil.WriteFile(path, profile, 0o644)
}
