package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// Container machine seccomp policy:
//
// vsock is not scoped by network namespaces, so even NetworkMode none
// could reach the host's vsock listeners: socket(AF_VSOCK) fails in every
// machine. Docker's default profile denies it; Podman's only since
// containers/container-libs eaec878 (Podman 5.4 still allows it), so
// Podman machines get machineSeccomp. Docker machines get it too
// (dockerSeccomp), since Docker's default allows mount only with
// CAP_SYS_ADMIN, which bootMounts' privileged exec lacks.
//
// socket(AF_ALG), the kernel crypto API, fails with EPERM (denyAlg), as in
// Docker's default since 29.4.3: on host kernels without the fix for
// CVE-2026-31431 ("Copy Fail") it writes the page cache of any readable file.
//
// New user namespaces (unshare, clone with CLONE_NEWUSER) fail with EPERM
// (clone3 ENOSYS, so libc falls back to clone) unless a feature needs
// them (guest.Requires.UserNS: podman, chrome). They give no host rights,
// but full capabilities in a new user+net namespace expose much more of
// the host kernel (nf_tables, overlayfs, fsconfig: most recent container
// escapes), even without sudo. UserNSLabel and vmchamp-info show the
// setting. Rootless Podman in a machine works only on a rootful engine:
// on rootless Podman the machine has only the user's 65536 ids, so its
// user's subordinate ids are unmapped. Strong isolation is the vm
// backend's (own kernel); setup's help says so.
//
// Kernel keyrings (keyctl, add_key, request_key) fail with ENOSYS, the
// profile default, so runtimes skip the session keyring as on an old
// kernel: only user namespaces separate keyrings, so on a rootful engine
// they would be the host user's and host root's. Docker's default denies
// them for the same reason.

// podmanSeccomp is Podman's default profile, verbatim from
// containers/container-libs dadba8bfe851 (common/pkg/seccomp/seccomp.json).
// Update by copying the file again.
//
//go:embed podman-seccomp.json
var podmanSeccomp []byte

// utsCalls set the hostname and the NIS domain name.
var utsCalls = []string{"sethostname", "setdomainname"}

// machineSeccomp is podmanSeccomp with denyAlg, denyKeyrings, denyUserNS
// and allowUTS: sethostname/setdomainname without CAP_SYS_ADMIN, as Docker
// allows. The kernel still checks CAP_SYS_ADMIN over the UTS namespace's
// owner, so machine root cannot change the machine's hostname, but a
// rootless Podman container can set its own (utsns=host instead would
// break --hostname). machineSeccompUserNS keeps user namespaces.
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

// seccompFor is the machine profile with or without user namespaces.
func seccompFor(userns bool) []byte {
	if userns {
		return machineSeccompUserNS
	}
	return machineSeccomp
}

// profileOf applies denyAlg, allowUTS, denyKeyrings and (without userns)
// denyUserNS to Podman's profile.
func profileOf(podman []byte, userns bool) ([]byte, error) {
	p, err := decodeProfile(podman)
	if err != nil {
		return nil, err
	}
	if err := denyAlg(&p); err != nil {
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

// seccompProfile is Podman's/Docker's profile JSON, fields in their
// order. Decoded strictly so an unknown upstream field fails, not vanishes.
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

// sysAdminOnly reports whether f is exactly CAP_SYS_ADMIN.
func (f seccompCond) sysAdminOnly() bool {
	return len(f.Arches) == 0 && slices.Equal(f.Caps, []string{"CAP_SYS_ADMIN"})
}

func (f seccompCond) empty() bool { return len(f.Caps)+len(f.Arches) == 0 }

// decodeProfile reads a profile, rejecting unknown fields.
func decodeProfile(profile []byte) (seccompProfile, error) {
	d := json.NewDecoder(bytes.NewReader(profile))
	d.DisallowUnknownFields()
	var p seccompProfile
	err := d.Decode(&p)
	return p, err
}

// encodeProfile is p as tab-indented JSON.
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

// allowUTS moves utsCalls from the CAP_SYS_ADMIN allow and deny rules
// into an unconditional allow rule. It fails unless exactly those two
// rules name them, so a changed upstream profile gets reviewed.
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

// afVsock and afAlg are the address families AF_VSOCK and AF_ALG.
const afVsock, afAlg = 40, 38

// socketDeny is the rule denying socket(family) with EPERM whatever the
// capabilities, masked to the low 32 bits as upstream's AF_VSOCK rule.
func socketDeny(family int, comment string) seccompRule {
	return seccompRule{Names: []string{"socket"}, Action: "SCMP_ACT_ERRNO",
		Args:     json.RawMessage(fmt.Sprintf(`[{"index":0,"value":4294967295,"valueTwo":%d,"op":"SCMP_CMP_MASKED_EQ"}]`, family)),
		Comment:  comment,
		ErrnoRet: json.RawMessage("1"), Errno: json.RawMessage(`"EPERM"`)}
}

// denyAlg adds a rule denying socket(AF_ALG) like upstream's AF_VSOCK
// one. It fails unless that rule is there, so a changed upstream profile
// gets reviewed. The 32-bit socketcall stays allowed (its arguments are
// out of seccomp's reach, and denying it breaks 32-bit networking,
// moby#52506): the host kernel's fix is the real one.
func denyAlg(p *seccompProfile) error {
	vsock, err := json.Marshal(socketDeny(afVsock, ""))
	if err != nil {
		return err
	}
	found := false
	for _, r := range p.Syscalls {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		found = found || jsonEqual(b, vsock)
	}
	if !found {
		return errors.New("no rule denies socket(AF_VSOCK) as expected")
	}
	p.Syscalls = append(p.Syscalls, socketDeny(afAlg, "vmchamp: AF_ALG, CVE-2026-31431 (Copy Fail) on unpatched host kernels"))
	return nil
}

// jsonEqual reports whether a and b are the same JSON value.
func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// keyringCalls are the kernel keyrings' calls.
var keyringCalls = []string{"keyctl", "add_key", "request_key"}

// enosys is ENOSYS, the profile default's errno.
const enosys = "38"

// denyKeyrings drops keyringCalls from allow rules so the default denies
// them with ENOSYS. It fails if the default differs or nothing allowed
// keyctl, so a changed upstream profile gets reviewed.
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

// usernsCalls create namespaces (denyUserNS).
var usernsCalls = []string{"clone", "clone3", "unshare"}

// s390 are the arches where clone's flags are the second argument.
var s390 = []string{"s390", "s390x"}

// denyUserNS removes usernsCalls from their unconditional allow rule and
// re-allows clone and unshare only without CLONE_NEWUSER (EPERM with it,
// as the kernel's own refusal). clone3's flags are invisible to seccomp,
// so it gets the default ENOSYS and libc falls back to clone. Fails on an
// unexpected upstream profile.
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

// seccompFile writes the profile into the user's cache, because Podman's
// seccomp= SecurityOpt is a path on the engine's host (inline JSON only
// in recent versions); a Podman machine sees it via the mounted home.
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
