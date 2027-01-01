package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// NetPools are the /16s the docker and podman features give their networks in
// the machine, in the order ChoosePool tries them: free of the host's
// networks, which the machine would else reach in Docker or Podman, not on
// the host's network. Not Docker's defaults (172.17-31, 192.168), nor netd's,
// Kubernetes', CGNAT's or the clouds' usual ranges.
var NetPools = []netip.Prefix{
	netip.MustParsePrefix("10.123.0.0/16"),
	netip.MustParsePrefix("10.124.0.0/16"),
	netip.MustParsePrefix("10.125.0.0/16"),
	netip.MustParsePrefix("10.126.0.0/16"),
	netip.MustParsePrefix("10.127.0.0/16"),
}

// DockerNet is the pool of the docker feature's daemon.json as the feature
// layer has it (host-independent: the layer is shared); NetPoolsApply
// moves it at start when the host has a network in it.
const DockerNet = "10.123.0.0/16"

// ChoosePool is prev (a pool so far) if it is one of NetPools and overlaps
// none of taken, so that it stays across starts, else the first of NetPools
// that does and is not in avoid; ok false if all do (prev then, or
// NetPools[0]).
func ChoosePool(prev netip.Prefix, taken []netip.Prefix, avoid ...netip.Prefix) (_ netip.Prefix, ok bool) {
	free := func(p netip.Prefix) bool {
		return !slices.Contains(avoid, p) && len(overlaps(p, taken)) == 0
	}
	if slices.Contains(NetPools, prev) && free(prev) {
		return prev, true
	}
	for _, p := range NetPools {
		if free(p) {
			return p, true
		}
	}
	if prev.IsValid() {
		return prev, false
	}
	return NetPools[0], false
}

// overlaps are the networks of taken that overlap p.
func overlaps(p netip.Prefix, taken []netip.Prefix) []netip.Prefix {
	var hit []netip.Prefix
	for _, t := range taken {
		if t.Overlaps(p) {
			hit = append(hit, t)
		}
	}
	return hit
}

// NetPoolsFree tells whether taken leaves one of NetPools free.
func NetPoolsFree(taken []netip.Prefix) bool {
	_, ok := ChoosePool(netip.Prefix{}, taken)
	return ok
}

// DockerConfig is Docker's config, written by the docker feature (only if
// there was none: then its pool is one of NetPools, which NetPoolsApply may
// move; a pool of the user's stays).
const DockerConfig = "/etc/docker/daemon.json"

// PodmanNetFile is vmchamp's drop-in with Podman's pool, written at start.
const PodmanNetFile = "/etc/containers/containers.conf.d/60-vmchamp-net.conf"

// NetPools lines: what NetPoolsApply tells, for the host to show.
const (
	NetPoolsWarn    = "warn: "
	NetPoolsNote    = "note: "
	NetPoolsRestart = "restart: " // a warning the machine's restart (stop, start) ends
)

// restartDocker restarts dockerd if it runs; a var for tests.
var restartDocker = func() error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil
	}
	return restartDockerBy(func(args ...string) (string, error) {
		out, err := exec.Command("systemctl", args...).CombinedOutput()
		if err != nil {
			err = fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
		}
		return string(out), err
	})
}

// restartDockerBy is restartDocker with systemctl. While the machine boots,
// dockerd may be starting: it has read the old config then, and systemd folds
// a try-restart (exit 0) into the start under way. So that start is stopped
// and made anew.
func restartDockerBy(systemctl func(args ...string) (string, error)) error {
	const unit = "docker.service"
	state, err := systemctl("show", "--property=ActiveState", "--value", unit)
	if err != nil {
		return err
	}
	if strings.TrimSpace(state) != "activating" {
		_, err := systemctl("try-restart", unit)
		return err
	}
	if _, err := systemctl("stop", unit); err != nil {
		return err
	}
	_, err = systemctl("start", unit)
	return err
}

// NetPoolsApply is `vmchamp internal guest netpools [--boot] NET...`, run as
// root by vmchamp start after Setup, with the networks the machine must not
// hide (the host's, the machine's own): it gives Docker's and Podman's
// networks in the machine a free pool of NetPools, the one they have if it is
// free. Docker's moves only with boot (the machine booted at this start):
// dockerd restarts for it.
func NetPoolsApply(out io.Writer, args []string) error {
	boot := false
	var taken []netip.Prefix
	for _, a := range args {
		switch {
		case a == "--boot":
			boot = true
			continue
		case a == "--":
			continue
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %s", a)
		}
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return fmt.Errorf("network %q: %w", a, err)
		}
		taken = append(taken, p.Masked())
	}
	if !exists(InfoFile) {
		return fmt.Errorf("runs only in a vmchamp machine (no %s)", InfoFile)
	}
	fs := readApplied().Features
	var docker netip.Prefix
	if _, ok := fs["docker"]; ok {
		var err error
		if docker, err = dockerPool(out, taken, boot); err != nil {
			fmt.Fprintf(out, "%sDocker's networks in the machine: %v\n", NetPoolsWarn, err)
		}
	}
	if _, ok := fs["podman"]; ok {
		if err := podmanPool(out, taken, docker); err != nil {
			fmt.Fprintf(out, "%sPodman's networks in the machine: %v\n", NetPoolsWarn, err)
		}
	}
	return nil
}

// netList is ps as "a, b".
func netList(ps []netip.Prefix) string {
	var s []string
	for _, p := range ps {
		s = append(s, p.String())
	}
	return strings.Join(s, ", ")
}

// noneFree is the warning when no pool is free.
func noneFree(who string, p netip.Prefix, taken []netip.Prefix, fix string) string {
	return fmt.Sprintf("%s%s networks in the machine (%s) overlap the host's %s, as do %s-%s: the machine reaches those addresses in %s, not on the host's network (%s)",
		NetPoolsWarn, who, p, netList(overlaps(p, taken)), NetPools[0].Addr(), NetPools[len(NetPools)-1], strings.TrimSuffix(who, "'s"), fix)
}

type dockerAddrPool struct {
	Base string `json:"base"`
	Size int    `json:"size"`
}

// vmchampDockerPool is the pool of daemon.json's bip and
// default-address-pools if they are as vmchamp writes them (bip the pool's
// .0.1/24, one pool of /24s); invalid if not.
func vmchampDockerPool(conf map[string]json.RawMessage) netip.Prefix {
	var bip string
	var pools []dockerAddrPool
	if json.Unmarshal(conf["bip"], &bip) != nil || json.Unmarshal(conf["default-address-pools"], &pools) != nil || len(pools) != 1 || pools[0].Size != 24 {
		return netip.Prefix{}
	}
	p, err := netip.ParsePrefix(pools[0].Base)
	if err != nil || !slices.Contains(NetPools, p) || bip != dockerBIP(p) {
		return netip.Prefix{}
	}
	return p
}

// dockerBIP is docker0's address in pool p.
func dockerBIP(p netip.Prefix) string {
	a := p.Addr().As4()
	a[3] = 1
	return netip.AddrFrom4(a).String() + "/24"
}

// dockerPool moves daemon.json's pool if it is vmchamp's and overlaps taken;
// it returns the pool Docker has then (invalid: not known).
func dockerPool(out io.Writer, taken []netip.Prefix, boot bool) (netip.Prefix, error) {
	f := path(DockerConfig)
	b, err := os.ReadFile(f)
	if errors.Is(err, fs.ErrNotExist) {
		return netip.Prefix{}, nil
	}
	if err != nil {
		return netip.Prefix{}, err
	}
	var conf map[string]json.RawMessage
	if err := json.Unmarshal(b, &conf); err != nil {
		return netip.Prefix{}, fmt.Errorf("%s: %w", DockerConfig, err)
	}
	cur := vmchampDockerPool(conf)
	if !cur.IsValid() {
		// The user's: theirs to change.
		var pools []dockerAddrPool
		_ = json.Unmarshal(conf["default-address-pools"], &pools)
		for _, pl := range pools {
			if p, err := netip.ParsePrefix(pl.Base); err == nil {
				if hit := overlaps(p.Masked(), taken); len(hit) > 0 {
					fmt.Fprintf(out, "%sDocker's networks in the machine (%s, %s's) overlap the host's %s: the machine reaches those addresses in Docker, not on the host's network\n",
						NetPoolsWarn, p.Masked(), DockerConfig, netList(hit))
				}
			}
		}
		return netip.Prefix{}, nil
	}
	p, ok := ChoosePool(cur, taken)
	if !ok {
		fmt.Fprintln(out, noneFree("Docker's", cur, taken, "set bip and default-address-pools in "+DockerConfig))
		return cur, nil
	}
	if p == cur {
		return cur, nil
	}
	if !boot {
		fmt.Fprintf(out, "%sDocker's networks in the machine (%s) overlap the host's %s: they move to %s when the machine boots again\n",
			NetPoolsRestart, cur, netList(overlaps(cur, taken)), p)
		return cur, nil
	}
	set := func(k string, v any) {
		conf[k], _ = json.Marshal(v)
	}
	set("bip", dockerBIP(p))
	set("default-address-pools", []dockerAddrPool{{Base: p.String(), Size: 24}})
	nb, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return cur, err
	}
	if err := writeAtomic(f, append(nb, '\n'), 0o644); err != nil {
		return cur, err
	}
	if err := restartDocker(); err != nil {
		return p, err
	}
	fmt.Fprintf(out, "%sDocker's networks in the machine moved to %s (%s overlaps the host's %s); networks made before (compose's) keep their addresses until made again\n",
		NetPoolsNote, p, cur, netList(overlaps(cur, taken)))
	return p, nil
}

// podmanSubnet is the setting default_subnet or default_subnet_pools,
// not commented out.
var podmanSubnet = regexp.MustCompile(`(?m)^[ \t]*default_subnet(_pools)?[ \t]*=`)

// podmanOurBase reads the pool of PodmanNetFile.
var podmanOurBase = regexp.MustCompile(`base = "([0-9./]+)"`)

// podmanVersion is `podman --version`'s output ("podman version 3.4.4");
// a var for tests.
var podmanVersion = func() string {
	out, _ := exec.Command("podman", "--version").Output()
	return string(out)
}

// podmanTakesPools tells whether the machine's Podman knows
// default_subnet_pools (4.0 and later); a version it cannot read counts
// as new.
func podmanTakesPools() bool {
	f := strings.Fields(podmanVersion())
	if len(f) == 0 {
		return true
	}
	major, _, _ := strings.Cut(f[len(f)-1], ".")
	n, err := strconv.Atoi(major)
	return err != nil || n >= 4
}

// podmanPool writes PodmanNetFile with a free pool, not docker's, unless a
// config of the user's sets Podman's networks. Podman reads it at its next
// command; networks made before keep their addresses.
func podmanPool(out io.Writer, taken []netip.Prefix, docker netip.Prefix) error {
	own := path(PodmanNetFile)
	confs, _ := filepath.Glob(path("/etc/containers/containers.conf.d/*.conf"))
	confs = append(confs, path("/etc/containers/containers.conf"))
	for _, c := range confs {
		if c == own {
			continue
		}
		if b, err := os.ReadFile(c); err == nil && podmanSubnet.Match(b) {
			// The user's: ours (after theirs) would override it.
			if err := os.Remove(own); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
	}
	var prev netip.Prefix
	if b, err := os.ReadFile(own); err == nil {
		if m := podmanOurBase.FindSubmatch(b); m != nil {
			prev, _ = netip.ParsePrefix(string(m[1]))
		}
	}
	var avoid []netip.Prefix
	if docker.IsValid() {
		avoid = append(avoid, docker)
	}
	p, ok := ChoosePool(prev, taken, avoid...)
	if !ok {
		fmt.Fprintln(out, noneFree("Podman's", p, taken, "set default_subnet and default_subnet_pools in a later file of /etc/containers/containers.conf.d"))
		if prev.IsValid() {
			return nil
		}
	}
	a := p.Addr().As4()
	lines := []string{
		"# vmchamp: Podman's networks in the machine in a pool free of the host's",
		"# networks (features docker and podman), chosen at every start.",
	}
	pools := `default_subnet_pools = [{ base = "` + p.String() + `", size = 24 }]`
	if !podmanTakesPools() {
		// Podman 3 (Ubuntu 22.04) warns of the key at every command: only
		// its default network in the pool; the pool, for the next start.
		lines = append(lines, `# Podman 3 takes no default_subnet_pools: base = "`+p.String()+`"`)
		pools = ""
	}
	lines = append(lines, "[network]", `default_subnet = "`+netip.PrefixFrom(netip.AddrFrom4(a), 24).String()+`"`)
	if pools != "" {
		lines = append(lines, pools)
	}
	conf := strings.Join(lines, "\n") + "\n"
	if b, err := os.ReadFile(own); err == nil && string(b) == conf {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		return err
	}
	if err := writeAtomic(own, []byte(conf), 0o644); err != nil {
		return err
	}
	if prev.IsValid() && p != prev {
		fmt.Fprintf(out, "%sPodman's networks in the machine moved to %s (%s overlaps the host's %s); networks made before keep their addresses until made again\n",
			NetPoolsNote, p, prev, netList(overlaps(prev, taken)))
	}
	return nil
}

// writeAtomic writes b to f by a rename.
func writeAtomic(f string, b []byte, mode os.FileMode) error {
	tmp := f + ".vmchamp-new"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, f)
}
