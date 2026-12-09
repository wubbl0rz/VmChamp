package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The machine profiles deny socket(AF_VSOCK) and socket(AF_ALG) with
// EPERM, whatever the capabilities; Podman's own only AF_VSOCK.
func TestMachineSeccompDeniesSocketFamilies(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile []byte
		family  uint64
		want    bool
	}{
		{"machine", machineSeccomp, afVsock, true},
		{"machine", machineSeccomp, afAlg, true},
		{"machine userns", machineSeccompUserNS, afVsock, true},
		{"machine userns", machineSeccompUserNS, afAlg, true},
		{"podman", podmanSeccomp, afAlg, false},
	} {
		if got := deniesSocket(t, c.profile, c.family); got != c.want {
			t.Errorf("%s: socket(%d) denied %v, want %v", c.name, c.family, got, c.want)
		}
	}
	p, _ := decodeProfile([]byte(`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["socket"],"action":"SCMP_ACT_ALLOW"}]}`))
	if err := denyAlg(&p); err == nil {
		t.Error("denyAlg took a profile without the AF_VSOCK rule")
	}
}

// deniesSocket reports whether profile has a rule denying socket(family)
// with EPERM for any capabilities.
func deniesSocket(t *testing.T, profile []byte, family uint64) bool {
	t.Helper()
	var p struct {
		DefaultAction string `json:"defaultAction"`
		Syscalls      []struct {
			Names    []string `json:"names"`
			Action   string   `json:"action"`
			ErrnoRet int      `json:"errnoRet"`
			Args     []struct {
				Index    uint64 `json:"index"`
				Value    uint64 `json:"value"`
				ValueTwo uint64 `json:"valueTwo"`
				Op       string `json:"op"`
			} `json:"args"`
			Includes map[string]any `json:"includes"`
			Excludes map[string]any `json:"excludes"`
		} `json:"syscalls"`
	}
	if err := json.Unmarshal(profile, &p); err != nil {
		t.Fatal(err)
	}
	if p.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Errorf("default action %s", p.DefaultAction)
	}
	for _, s := range p.Syscalls {
		if len(s.Names) != 1 || s.Names[0] != "socket" || s.Action != "SCMP_ACT_ERRNO" || s.ErrnoRet != 1 ||
			len(s.Args) != 1 || len(s.Includes)+len(s.Excludes) != 0 {
			continue
		}
		a := s.Args[0]
		if a.Index == 0 && (a.Op == "SCMP_CMP_EQ" && a.Value == family || a.Op == "SCMP_CMP_MASKED_EQ" && a.Value == 0xffffffff && a.ValueTwo == family) {
			return true
		}
	}
	return false
}

// machineSeccompUserNS is podmanSeccomp but for the AF_ALG rule (after
// upstream's rules), sethostname and setdomainname, which it allows
// without conditions, and the keyring calls, which it leaves to the
// default; allowUTS fails on a profile that does not have the two rules
// it changes.
func TestMachineSeccompAllowsUTS(t *testing.T) {
	type rule struct {
		Names    []string       `json:"names"`
		Action   string         `json:"action"`
		Includes map[string]any `json:"includes"`
		Excludes map[string]any `json:"excludes"`
	}
	var orig, got struct {
		DefaultAction string `json:"defaultAction"`
		Syscalls      []rule `json:"syscalls"`
	}
	if err := json.Unmarshal(podmanSeccomp, &orig); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(machineSeccompUserNS, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Syscalls) != len(orig.Syscalls)+2 || got.DefaultAction != orig.DefaultAction {
		t.Fatalf("%d rules, was %d", len(got.Syscalls), len(orig.Syscalls))
	}
	changed := 0
	for i, o := range orig.Syscalls {
		g := got.Syscalls[i]
		names := slices.DeleteFunc(slices.Clone(o.Names), func(n string) bool { return slices.Contains(utsCalls, n) })
		if len(names) != len(o.Names) {
			changed++
		}
		names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(keyringCalls, n) })
		if !slices.Equal(g.Names, names) || g.Action != o.Action {
			t.Errorf("rule %d: %v %s, was %v %s", i, g.Names, g.Action, o.Names, o.Action)
		}
	}
	if alg := got.Syscalls[len(orig.Syscalls)]; !slices.Equal(alg.Names, []string{"socket"}) || alg.Action != "SCMP_ACT_ERRNO" {
		t.Errorf("the rule after upstream's: %+v", alg)
	}
	last := got.Syscalls[len(got.Syscalls)-1]
	if changed != 2 || !slices.Equal(last.Names, utsCalls) || last.Action != "SCMP_ACT_ALLOW" || len(last.Includes)+len(last.Excludes) != 0 {
		t.Errorf("%d rules changed, the new one %+v", changed, last)
	}
	p, err := decodeProfile(machineSeccompUserNS)
	if err != nil {
		t.Fatal(err)
	}
	if err := allowUTS(&p); err == nil {
		t.Error("allowUTS took a profile without the rules")
	}
	p, _ = decodeProfile([]byte(`{"syscalls":[{"names":["sethostname"],"action":"SCMP_ACT_ALLOW"}]}`))
	if err := allowUTS(&p); err == nil {
		t.Error("allowUTS took a rule of another form")
	}
}

// evalRule is a rule as evalSeccomp reads it.
type evalRule struct {
	Names    []string `json:"names"`
	Action   string   `json:"action"`
	ErrnoRet *int     `json:"errnoRet"`
	Args     []struct {
		Index    int    `json:"index"`
		Value    uint64 `json:"value"`
		ValueTwo uint64 `json:"valueTwo"`
		Op       string `json:"op"`
	} `json:"args"`
	Includes struct {
		Caps   []string `json:"caps"`
		Arches []string `json:"arches"`
	} `json:"includes"`
	Excludes struct {
		Caps   []string `json:"caps"`
		Arches []string `json:"arches"`
	} `json:"excludes"`
}

// evalSeccomp is what profile does to call name with args on arch without capabilities:
// "allow" or the errno. It knows EQ, NE and MASKED_EQ; another operator fails the test.
func evalSeccomp(t *testing.T, profile []byte, arch, name string, args ...uint64) any {
	t.Helper()
	var p struct {
		DefaultErrnoRet int        `json:"defaultErrnoRet"`
		Syscalls        []evalRule `json:"syscalls"`
	}
	if err := json.Unmarshal(profile, &p); err != nil {
		t.Fatal(err)
	}
	var found []any
	for _, r := range p.Syscalls {
		if !slices.Contains(r.Names, name) || len(r.Includes.Caps) > 0 ||
			len(r.Includes.Arches) > 0 && !slices.Contains(r.Includes.Arches, arch) || slices.Contains(r.Excludes.Arches, arch) {
			continue
		}
		match := true
		for _, a := range r.Args {
			v := uint64(0)
			if a.Index < len(args) {
				v = args[a.Index]
			}
			switch a.Op {
			case "SCMP_CMP_EQ":
				match = match && v == a.Value
			case "SCMP_CMP_NE":
				match = match && v != a.Value
			case "SCMP_CMP_MASKED_EQ":
				match = match && v&a.Value == a.ValueTwo
			default:
				t.Fatalf("operator %s", a.Op)
			}
		}
		if !match {
			continue
		}
		if r.Action == "SCMP_ACT_ALLOW" {
			found = append(found, "allow")
		} else if r.ErrnoRet != nil {
			found = append(found, *r.ErrnoRet)
		}
	}
	switch len(found) {
	case 0:
		return p.DefaultErrnoRet
	case 1:
		return found[0]
	}
	t.Fatalf("%s(%v) on %s: rules disagree: %v", name, args, arch, found)
	return nil
}

// Kernel keyrings: ENOSYS in every machine.
func TestSeccompDeniesKeyrings(t *testing.T) {
	for _, profile := range [][]byte{machineSeccomp, machineSeccompUserNS} {
		for _, c := range keyringCalls {
			if got := evalSeccomp(t, profile, "amd64", c, 0); got != 38 {
				t.Errorf("%s: %v, want ENOSYS", c, got)
			}
		}
		if got := evalSeccomp(t, podmanSeccomp, "amd64", "keyctl", 0); got != "allow" {
			t.Errorf("podman's own profile: keyctl %v (the test sees nothing)", got)
		}
	}
	p, _ := decodeProfile([]byte(`{"defaultAction":"SCMP_ACT_ERRNO","defaultErrnoRet":1,"syscalls":[{"names":["keyctl","read"],"action":"SCMP_ACT_ALLOW"}]}`))
	if err := denyKeyrings(&p); err == nil {
		t.Error("denyKeyrings took a profile whose default is EPERM")
	}
	p, _ = decodeProfile([]byte(`{"defaultAction":"SCMP_ACT_ERRNO","defaultErrnoRet":38,"syscalls":[{"names":["read"],"action":"SCMP_ACT_ALLOW"}]}`))
	if err := denyKeyrings(&p); err == nil {
		t.Error("denyKeyrings took a profile without keyctl")
	}
}

// Without user namespaces: unshare and clone with CLONE_NEWUSER fail
// with EPERM, clone3 with ENOSYS; the rest of clone and unshare (threads,
// fork, other namespaces, which the kernel refuses without the
// capability) is allowed. With them all of it is allowed.
func TestSeccompUserNS(t *testing.T) {
	const (
		threads  = 0x3d0f00 // CLONE_VM|CLONE_FS|CLONE_FILES|CLONE_SIGHAND|CLONE_THREAD|...
		newNS    = 0x20000
		newNet   = 0x40000000
		sigchld  = 17
		fork     = sigchld
		newUser  = cloneNewUser
		userNet  = newUser | newNet | newNS
		enosysNo = 38
	)
	for _, arch := range []string{"amd64", "arm64"} {
		for _, c := range []struct {
			call  string
			flags uint64
			with  any
			witho any
		}{
			{"clone", threads, "allow", "allow"},
			{"clone", fork, "allow", "allow"},
			{"clone", newNS | sigchld, "allow", "allow"},
			{"clone", newUser | sigchld, "allow", 1},
			{"clone", userNet | sigchld, "allow", 1},
			{"unshare", newNS, "allow", "allow"},
			{"unshare", newNet, "allow", "allow"},
			{"unshare", newUser, "allow", 1},
			{"unshare", userNet, "allow", 1},
			{"clone3", 0, "allow", enosysNo},
		} {
			if got := evalSeccomp(t, machineSeccompUserNS, arch, c.call, c.flags); got != c.with {
				t.Errorf("%s with user namespaces: %s(%#x) %v, want %v", arch, c.call, c.flags, got, c.with)
			}
			if got := evalSeccomp(t, machineSeccomp, arch, c.call, c.flags); got != c.witho {
				t.Errorf("%s without user namespaces: %s(%#x) %v, want %v", arch, c.call, c.flags, got, c.witho)
			}
		}
	}
	// s390x: clone's flags are its second argument.
	if got := evalSeccomp(t, machineSeccomp, "s390x", "clone", 0, newUser); got != 1 {
		t.Errorf("s390x clone(0, CLONE_NEWUSER): %v", got)
	}
	if got := evalSeccomp(t, machineSeccomp, "s390x", "clone", newUser, fork); got != "allow" {
		t.Errorf("s390x clone(sp, SIGCHLD): %v", got)
	}
	for _, bad := range []string{
		`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["clone","unshare"],"action":"SCMP_ACT_ALLOW"}]}`,
		`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["clone","clone3","unshare"],"action":"SCMP_ACT_ALLOW","includes":{"caps":["CAP_SYS_ADMIN"]}}]}`,
		`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["clone","clone3","unshare"],"action":"SCMP_ACT_ALLOW"},{"names":["clone"],"action":"SCMP_ACT_ALLOW"}]}`,
	} {
		p, err := decodeProfile([]byte(bad))
		if err != nil {
			t.Fatal(err)
		}
		if err := denyUserNS(&p); err == nil {
			t.Errorf("denyUserNS took %s", bad)
		}
	}
}

// seccompFile writes each profile once and again when it differs.
func TestSeccompFile(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, userns := range []bool{false, true} {
		for range 2 {
			path, err := seccompFile(userns)
			if err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, seccompFor(userns)) {
				t.Fatalf("%s: %v", path, err)
			}
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o644 {
				t.Errorf("%s: %v %v", path, fi, err)
			}
			if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	a, _ := seccompFile(false)
	b, _ := seccompFile(true)
	if a == b {
		t.Errorf("one file for both: %s", a)
	}
	if es, _ := os.ReadDir(filepath.Dir(a)); len(es) != 2 {
		t.Errorf("left over: %v", es)
	}
}
