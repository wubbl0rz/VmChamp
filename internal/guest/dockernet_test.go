package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestChoosePool(t *testing.T) {
	p := netip.MustParsePrefix
	for _, c := range []struct {
		name  string
		prev  netip.Prefix
		taken []netip.Prefix
		avoid []netip.Prefix
		want  string
		ok    bool
	}{
		{"free", p("10.123.0.0/16"), []netip.Prefix{p("192.168.1.0/24")}, nil, "10.123.0.0/16", true},
		{"host in 10.123", p("10.123.0.0/16"), []netip.Prefix{p("10.123.0.0/24")}, nil, "10.124.0.0/16", true},
		{"prev kept", p("10.125.0.0/16"), []netip.Prefix{p("10.123.0.0/24")}, nil, "10.125.0.0/16", true},
		{"prev taken now", p("10.125.0.0/16"), []netip.Prefix{p("10.125.9.0/24")}, nil, "10.123.0.0/16", true},
		{"no prev", netip.Prefix{}, []netip.Prefix{p("10.123.0.0/24")}, nil, "10.124.0.0/16", true},
		{"avoid docker's", netip.Prefix{}, []netip.Prefix{p("10.123.0.0/24")}, []netip.Prefix{p("10.124.0.0/16")}, "10.125.0.0/16", true},
		{"all taken", p("10.123.0.0/16"), []netip.Prefix{p("10.0.0.0/8")}, nil, "10.123.0.0/16", false},
		{"all taken, no prev", netip.Prefix{}, []netip.Prefix{p("10.0.0.0/8")}, nil, "10.123.0.0/16", false},
	} {
		got, ok := ChoosePool(c.prev, c.taken, c.avoid...)
		if got.String() != c.want || ok != c.ok {
			t.Errorf("%s: %s %v, want %s %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// The docker feature's daemon.json as the layer writes it (and its
// firewall-backend on some kernels).
const layerDaemonJSON = `{
  "bip": "10.123.0.1/24",
  "default-address-pools": [{"base": "10.123.0.0/16", "size": 24}],
  "firewall-backend": "nftables"
}
`

func netPoolsRoot(t *testing.T, features string, files map[string]string) *int {
	t.Helper()
	all := map[string]string{InfoFile: "name=p\n", AppliedFile: `{"features": {` + features + `}}`}
	for k, v := range files {
		all[k] = v
	}
	fakeRoot(t, all)
	restarts := 0
	old := restartDocker
	restartDocker = func() error { restarts++; return nil }
	t.Cleanup(func() { restartDocker = old })
	setPodmanVersion(t, "podman version 5.4.2\n")
	return &restarts
}

func setPodmanVersion(t *testing.T, v string) {
	t.Helper()
	old := podmanVersion
	podmanVersion = func() string { return v }
	t.Cleanup(func() { podmanVersion = old })
}

// Podman 3 (Ubuntu 22.04) knows no default_subnet_pools and warns of it
// at every podman command (weekly 2026-12-11): only default_subnet, the
// pool in a comment so a move is still told; a machine upgraded to
// Podman 4 gets the pools at its next start.
func TestNetPoolsPodman3(t *testing.T) {
	netPoolsRoot(t, `"podman": {}`, nil)
	setPodmanVersion(t, "podman version 3.4.4\n")
	runNetPools(t, "--boot", "10.123.0.0/24")
	b, err := os.ReadFile(path(PodmanNetFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "default_subnet_pools =") || !strings.Contains(string(b), `default_subnet = "10.124.0.0/24"`) {
		t.Errorf("drop-in:\n%s", b)
	}
	if out := runNetPools(t, "10.124.3.0/24"); !strings.Contains(out, "moved to 10.123.0.0/16") {
		t.Errorf("out %q", out)
	}
	setPodmanVersion(t, "podman version 4.9.3\n")
	runNetPools(t, "--boot")
	if b, _ := os.ReadFile(path(PodmanNetFile)); !strings.Contains(string(b), `default_subnet_pools = [{ base = "10.123.0.0/16", size = 24 }]`) {
		t.Errorf("after the upgrade:\n%s", b)
	}
	for v, want := range map[string]bool{"podman version 3.4.4": false, "podman version 4.0.0": true, "podman version 10.1": true, "": true, "podman version x": true} {
		setPodmanVersion(t, v)
		if got := podmanTakesPools(); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

func runNetPools(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := NetPoolsApply(&out, args); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func daemonPool(t *testing.T) (bip, base string, fwKept bool) {
	t.Helper()
	b, err := os.ReadFile(path(DockerConfig))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		BIP   string           `json:"bip"`
		Pools []dockerAddrPool `json:"default-address-pools"`
		FW    string           `json:"firewall-backend"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if len(c.Pools) != 1 || c.Pools[0].Size != 24 {
		t.Fatalf("pools %+v", c.Pools)
	}
	return c.BIP, c.Pools[0].Base, c.FW == "nftables"
}

// A host with 10.123.0.0/24 (a vmchamp machine with docker: nested) moves
// Docker in the machine to 10.124.0.0/16 at boot; the rest of daemon.json
// stays, dockerd restarts.
func TestNetPoolsDockerMoves(t *testing.T) {
	restarts := netPoolsRoot(t, `"docker": {}`, map[string]string{DockerConfig: layerDaemonJSON})
	out := runNetPools(t, "--boot", "10.123.0.0/24", "10.0.2.0/24")
	bip, base, fw := daemonPool(t)
	if bip != "10.124.0.1/24" || base != "10.124.0.0/16" || !fw {
		t.Errorf("daemon.json: bip %s, pool %s, firewall-backend kept %v", bip, base, fw)
	}
	if *restarts != 1 {
		t.Errorf("%d restarts", *restarts)
	}
	if !strings.HasPrefix(out, NetPoolsNote+"Docker's networks in the machine moved to 10.124.0.0/16 (10.123.0.0/16 overlaps the host's 10.123.0.0/24)") {
		t.Errorf("out %q", out)
	}
	// The next boot keeps it, though 10.123 is free again.
	if out := runNetPools(t, "--boot", "192.168.1.0/24"); out != "" || *restarts != 1 {
		t.Errorf("again: %q, %d restarts", out, *restarts)
	}
	if _, base, _ := daemonPool(t); base != "10.124.0.0/16" {
		t.Errorf("prev not kept: %s", base)
	}
}

// A machine that runs already (not booted at this start) keeps Docker's
// pool: a restart of dockerd would stop the user's containers.
func TestNetPoolsDockerRunning(t *testing.T) {
	restarts := netPoolsRoot(t, `"docker": {}`, map[string]string{DockerConfig: layerDaemonJSON})
	out := runNetPools(t, "10.123.0.0/24")
	if _, base, _ := daemonPool(t); base != "10.123.0.0/16" || *restarts != 0 {
		t.Errorf("changed a running machine: %s, %d restarts", base, *restarts)
	}
	if !strings.HasPrefix(out, NetPoolsRestart) || !strings.Contains(out, "they move to 10.124.0.0/16") {
		t.Errorf("out %q", out)
	}
}

// No pool free: Docker keeps its, with one warning.
func TestNetPoolsNoneFree(t *testing.T) {
	restarts := netPoolsRoot(t, `"docker": {}`, map[string]string{DockerConfig: layerDaemonJSON})
	out := runNetPools(t, "--boot", "10.0.0.0/8")
	if _, base, _ := daemonPool(t); base != "10.123.0.0/16" || *restarts != 0 {
		t.Errorf("%s, %d restarts", base, *restarts)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, NetPoolsWarn) || !strings.Contains(out, "overlap the host's 10.0.0.0/8") {
		t.Errorf("out %q", out)
	}
}

// A daemon.json of the user's stays as it is; an overlap is told.
func TestNetPoolsDockerUsers(t *testing.T) {
	users := `{"bip": "10.123.5.1/24", "default-address-pools": [{"base": "10.123.0.0/16", "size": 26}]}`
	restarts := netPoolsRoot(t, `"docker": {}`, map[string]string{DockerConfig: users})
	out := runNetPools(t, "--boot", "10.123.0.0/24")
	if b, _ := os.ReadFile(path(DockerConfig)); string(b) != users || *restarts != 0 {
		t.Errorf("changed the user's: %s", b)
	}
	if !strings.Contains(out, "10.123.0.0/16, /etc/docker/daemon.json's") {
		t.Errorf("out %q", out)
	}
}

// Without the docker feature nothing changes, though a daemon.json is there.
func TestNetPoolsNoFeature(t *testing.T) {
	restarts := netPoolsRoot(t, `"build": {}`, map[string]string{DockerConfig: layerDaemonJSON})
	if out := runNetPools(t, "--boot", "10.123.0.0/24"); out != "" || *restarts != 0 {
		t.Errorf("%q", out)
	}
	if _, err := os.Stat(path(PodmanNetFile)); err == nil {
		t.Error("podman drop-in without podman")
	}
}

// Outside a vmchamp machine it refuses.
func TestNetPoolsNotMachine(t *testing.T) {
	fakeRoot(t, map[string]string{DockerConfig: layerDaemonJSON})
	if err := NetPoolsApply(&bytes.Buffer{}, []string{"--boot", "10.123.0.0/24"}); err == nil {
		t.Error("no error")
	}
}

// Podman gets a pool free of the host's and apart from Docker's, kept
// across starts; a setting of the user's wins.
func TestNetPoolsPodman(t *testing.T) {
	netPoolsRoot(t, `"docker": {}, "podman": {}`, map[string]string{DockerConfig: layerDaemonJSON})
	if out := runNetPools(t, "--boot", "10.123.0.0/24"); strings.Contains(out, "Podman") {
		t.Errorf("first write told: %q", out)
	}
	b, err := os.ReadFile(path(PodmanNetFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `default_subnet = "10.125.0.0/24"`) || !strings.Contains(string(b), `base = "10.125.0.0/16", size = 24`) {
		t.Errorf("drop-in:\n%s", b)
	}
	// Kept while free.
	runNetPools(t, "--boot", "10.123.0.0/24")
	if b2, _ := os.ReadFile(path(PodmanNetFile)); !bytes.Equal(b, b2) {
		t.Errorf("drop-in changed:\n%s", b2)
	}
	// A running machine too: Podman has no daemon to restart.
	out := runNetPools(t, "10.125.3.0/24")
	if b, _ := os.ReadFile(path(PodmanNetFile)); !strings.Contains(string(b), `base = "10.123.0.0/16"`) {
		t.Errorf("drop-in:\n%s", b)
	}
	if !strings.Contains(out, NetPoolsNote+"Podman's networks in the machine moved to 10.123.0.0/16") {
		t.Errorf("out %q", out)
	}
	write(t, "/etc/containers/containers.conf", "[network]\ndefault_subnet_pools = [{base = \"10.50.0.0/16\", size = 24}]\n")
	runNetPools(t, "--boot")
	if _, err := os.Stat(path(PodmanNetFile)); err == nil {
		t.Error("drop-in over the user's setting")
	}
}

// A dockerd that is just starting has read the old config, and systemd folds
// a try-restart into that start (nightly 2026-12-31, ubuntu22): it is stopped
// and started.
func TestRestartDockerBy(t *testing.T) {
	const show = "show --property=ActiveState --value docker.service"
	for _, tc := range []struct {
		state string
		want  []string
	}{
		{"active", []string{show, "try-restart docker.service"}},
		{"inactive", []string{show, "try-restart docker.service"}},
		{"failed", []string{show, "try-restart docker.service"}},
		{"activating", []string{show, "stop docker.service", "start docker.service"}},
	} {
		var got []string
		err := restartDockerBy(func(args ...string) (string, error) {
			got = append(got, strings.Join(args, " "))
			if args[0] == "show" {
				return tc.state + "\n", nil
			}
			return "", nil
		})
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, %v, want %q", tc.state, got, err, tc.want)
		}
	}
	for _, fail := range []string{"show", "stop", "start"} {
		err := restartDockerBy(func(args ...string) (string, error) {
			if args[0] == fail {
				return "", errors.New(fail + " failed")
			}
			return "activating", nil
		})
		if err == nil || err.Error() != fail+" failed" {
			t.Errorf("%s fails: %v", fail, err)
		}
	}
}
