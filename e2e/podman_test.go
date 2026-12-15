//go:build e2e

package e2e

import (
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

var helloRe = regexp.MustCompile(`Hello (from Docker!|Podman World)`)

// hubMirror is where tests pull Docker Hub's official images from:
// Google's public mirror of Docker Hub, without Docker Hub's anonymous
// pull limit (100 an hour, hit by the weekly from an empty cache), and
// without a login. Only mirror.gcr.io serves a pull (its layers too).
// vmchamp itself still pulls from Docker Hub.
const hubMirror = "mirror.gcr.io/library/"

// podmanRefused is the keyword of why start refuses feature podman on b/d
// ("rootless" engine, "alma8" container), "" if allowed. Wording:
// internal/settings/rootlesspodman_test.go, internal/guest/requires_test.go.
func podmanRefused(b string, d *plan.Distro) string {
	if b == "vm" {
		return ""
	}
	info, _ := engineCmd(b, 30*time.Second, "info", "--format", "{{json .SecurityOptions}}")
	switch {
	case strings.Contains(info, "rootless"):
		return "rootless"
	case d.Name == "alma8":
		return "alma8"
	}
	return ""
}

// podmanRefusal: start of m is refused naming podman and want, before any build.
func podmanRefusal(t *testing.T, m *machine, want string) {
	t.Helper()
	out, err := m.run(t, time.Minute, "start", "--detach")
	// alma8 on rootless Podman: either refusal will do.
	if !refusedErr(out, err) || !hasWords(out, "podman") || !(hasWords(out, want) || m.distro.Name == "alma8" && hasWords(out, "alma8")) {
		t.Errorf("start not refused (want exit 1, error: naming podman and %q): %v\n%s", want, err, indent(out))
	}
	if st := m.statusJSON(t); st.State != "none" {
		t.Errorf("a machine (%s) after the refused start", st.State)
	}
}

// podmanChecks: rootless Podman as the user without sudo; storage on the
// machine's disk (plan.PodmanStorageDir), not in home; newuidmap without
// setuid; API socket enabled. No podman-docker (clashes with feature
// docker). On container backends it returns the storage volume's name
// for the check after rm.
// podmanCgroupDiag prints which controllers the user's systemd has and
// passes on, for a podman run that failed ("crun: controller pids is not
// available").
const podmanCgroupDiag = `u=/sys/fs/cgroup/user.slice/user-$(id -u).slice/user@$(id -u).service
echo "own: $(cat /proc/self/cgroup)"
echo "user@: has [$(cat $u/cgroup.controllers)] passes on [$(cat $u/cgroup.subtree_control)]"
for d in $u/*/ $u/*/*/; do echo "  ${d#$u/}: has [$(cat $d/cgroup.controllers 2>/dev/null)] passes on [$(cat $d/cgroup.subtree_control 2>/dev/null)]"; done
systemctl show -p ActiveEnterTimestamp "user@$(id -u).service"; date
echo "a scope in app.slice: $(systemd-run --user --scope -q -p Delegate=yes sh -c 'cat "/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)/cgroup.controllers"' 2>&1)"
echo "a scope in user.slice: $(systemd-run --user --scope -q --slice=user.slice -p Delegate=yes sh -c 'cat "/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)/cgroup.controllers"' 2>&1)"
journalctl -b --no-pager 2>&1 | tail -n 60
podman run --rm ` + hubMirror + `hello-world >/dev/null 2>&1; echo "again: $?"`

func podmanChecks(t *testing.T, m *machine, withDocker bool) (vol string) {
	u := strings.TrimSpace(m.sh(t, "id -un"))
	conf := m.sh(t, `grep -h '^rootless_storage_path' /etc/containers/storage.conf; grep -c "^`+u+`:" /etc/subuid /etc/subgid; stat -c '%A %U %n' /usr/bin/newuidmap /usr/bin/newgidmap `+plan.PodmanStorageDir+`/`+u)
	for _, want := range []string{
		`rootless_storage_path = "` + plan.PodmanStorageDir + `/$USER/storage"`,
		"/etc/subuid:1\n", "/etc/subgid:1\n",
		"-rwxr-xr-x root /usr/bin/newuidmap\n", "-rwxr-xr-x root /usr/bin/newgidmap\n",
		"drwx------ " + u + " " + plan.PodmanStorageDir + "/" + u + "\n",
	} {
		if !strings.Contains(conf+"\n", want) {
			t.Errorf("no %q in:\n%s", want, indent(conf))
		}
	}
	if out, err := m.ssh(t, sshTimeout, "systemctl --user is-enabled podman.socket"); err != nil || strings.TrimSpace(out) != "enabled" {
		t.Errorf("the user's podman.socket: %v %s", err, out)
	}
	if m.backend != "vm" {
		out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format",
			`{{range .Mounts}}{{if eq .Destination "`+plan.PodmanStorageDir+`"}}{{.Type}} {{.Name}}{{end}}{{end}}`, m.vmName())
		f := strings.Fields(out)
		if err != nil || len(f) != 2 || f[0] != "volume" {
			t.Errorf("the machine's mount at %s: %v %q", plan.PodmanStorageDir, err, out)
		} else {
			vol = f[1]
		}
	}
	out, err := m.ssh(t, 2*time.Minute, "podman info --format '{{.Store.GraphRoot}} {{.Store.GraphDriverName}}' 2>&1")
	if want := plan.PodmanStorageDir + "/" + u + "/storage overlay"; err != nil || !strings.Contains(out, want) {
		t.Errorf("podman info: %v, want %q in:\n%s", err, want, indent(out))
	}
	t.Logf("podman info: %s", strings.TrimSpace(out))
	t1 := time.Now()
	out, err = m.ssh(t, 5*time.Minute, "podman run --rm "+hubMirror+"hello-world 2>&1")
	if err != nil || !helloRe.MatchString(out) {
		t.Errorf("podman run --rm hello-world: %v\n%s", err, indent(out))
		diag, _ := m.ssh(t, time.Minute, podmanCgroupDiag)
		t.Logf("the user's control groups:\n%s", indent(diag))
	}
	t.Logf("podman run --rm hello-world: %v", time.Since(t1).Round(100*time.Millisecond))
	if !withDocker {
		if out, err := m.ssh(t, sshTimeout, "command -v docker"); err == nil {
			t.Errorf("a docker command with podman alone: %s", out)
		}
	}
	out, err = m.ssh(t, 5*time.Minute, "podman run --rm -v /work:/w:ro "+hubMirror+"alpine:latest sh -c 'id -u; ls /w; wget -q -O /dev/null https://deb.debian.org/ && echo reached' 2>&1")
	if err != nil || !regexp.MustCompile(`(?m)^0$`).MatchString(out) || !regexp.MustCompile(`(?m)^probe$`).MatchString(out) || !strings.Contains(out, "reached") {
		t.Errorf("a container with /work and the internet: %v\n%s", err, indent(out))
	}
	// Podman's networks: a pool free of the host's networks, apart from
	// Docker's (guest.NetPoolsApply's drop-in).
	var avoid []netip.Prefix
	if withDocker {
		avoid = append(avoid, dockerPoolWant())
	}
	pool, _ := guest.ChoosePool(netip.Prefix{}, netd.HostNetworks(), avoid...)
	ver := strings.Fields(m.sh(t, "podman --version"))
	if len(ver) > 0 && strings.HasPrefix(ver[len(ver)-1], "3.") {
		// Podman 3 (Ubuntu 22.04, CNI) knows no default_subnet_pools: only
		// its default network in the pool, and no warning at any command.
		out, err = m.ssh(t, 2*time.Minute, "podman network ls 2>&1; cat "+guest.PodmanNetFile)
		first := netip.PrefixFrom(pool.Addr(), 24).String()
		if err != nil || strings.Contains(out, "level=warning") || !strings.Contains(out, `default_subnet = "`+first+`"`) || strings.Contains(out, "default_subnet_pools =") {
			t.Errorf("Podman 3's default network in %s: %v\n%s", pool, err, indent(out))
		}
		t.Logf("Podman's pool: %s (Podman 3: its default network only)", pool)
		return podmanStorageHome(t, m, vol)
	}
	out, err = m.ssh(t, 2*time.Minute, "podman network create vmchamptest >/dev/null && podman network inspect -f '{{range .Subnets}}{{.Subnet}}{{end}}' vmchamptest; podman network rm vmchamptest >/dev/null; cat "+guest.PodmanNetFile)
	if err != nil || !strings.HasPrefix(out, strings.TrimSuffix(pool.Addr().String(), "0.0")) || !strings.Contains(out, `base = "`+pool.String()+`"`) {
		t.Errorf("Podman's networks in %s: %v\n%s", pool, err, indent(out))
	}
	t.Logf("Podman's pool: %s", pool)
	return podmanStorageHome(t, m, vol)
}

// podmanStorageHome: nothing of Podman's storage in the home; vol passes through.
func podmanStorageHome(t *testing.T, m *machine, vol string) string {
	t.Helper()
	if out, err := m.ssh(t, sshTimeout, "ls -d ~/.local/share/containers/storage 2>&1"); err == nil {
		t.Errorf("Podman's storage in the home: %s", out)
	}
	return vol
}

// dockerPoolWant is the pool vmchamp gives Docker in a new machine on this
// host (guest.NetPoolsApply): 10.123.0.0/16 unless the host has a network
// in it (the workvm's own docker0: 10.124.0.0/16).
func dockerPoolWant() netip.Prefix {
	p, _ := guest.ChoosePool(netip.MustParsePrefix(guest.DockerNet), netd.HostNetworks())
	return p
}

// dockerChecks: feature docker beside podman (no package clash): docker is
// real Docker (not podman-docker), docker0 and compose networks in the pool
// free of the host's networks (dockerPoolWant, daemon.json); a container
// reaches the internet and a published port.
func dockerChecks(t *testing.T, m *machine) {
	if out, err := m.ssh(t, time.Minute, "docker version 2>&1"); err != nil || strings.Contains(out, "Podman") || !strings.Contains(out, "Server:") {
		t.Errorf("docker version: %v\n%s", err, indent(out))
	}
	t1 := time.Now()
	out, err := m.ssh(t, 5*time.Minute, "docker run --rm "+hubMirror+"hello-world 2>&1")
	if err != nil || !helloRe.MatchString(out) {
		t.Errorf("docker run --rm hello-world: %v\n%s", err, indent(out))
	}
	t.Logf("docker run --rm hello-world: %v", time.Since(t1).Round(100*time.Millisecond))
	// dockerd may start on first use (docker.socket): docker0 after.
	got := m.sh(t, "docker network create vmchamptest >/dev/null && docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}' vmchamptest; docker network rm vmchamptest >/dev/null; ip -4 -o addr show docker0; cat /etc/docker/daemon.json")
	pool := dockerPoolWant()
	a := pool.Addr().As4()
	a[3] = 1
	net := strings.TrimSuffix(pool.Addr().String(), "0.0")
	if !strings.Contains(got, "inet "+netip.AddrFrom4(a).String()+"/24") || !strings.Contains(got, `"base": "`+pool.String()+`"`) || !strings.HasPrefix(got, net) {
		t.Errorf("docker0 and networks in %s (host's networks %v):\n%s", pool, netd.HostNetworks(), indent(got))
	}
	t.Logf("Docker's pool: %s", pool)
	// Firewall: nftables plus vmchamp's IPv4-forwarding drop-in where the
	// kernel lacks xt_addrtype (EL 10.3); else Docker's default iptables.
	got = m.sh(t, `if PATH=$PATH:/usr/sbin:/sbin modprobe -n -q xt_addrtype; then echo addrtype; fi; grep -o '"firewall-backend": "[a-z]*"' /etc/docker/daemon.json; cat /etc/sysctl.d/90-vmchamp-docker.conf 2>/dev/null; echo forward=$(cat /proc/sys/net/ipv4/ip_forward)`)
	nft := !strings.HasPrefix(got, "addrtype\n")
	if strings.Contains(got, `"firewall-backend": "nftables"`) != nft || strings.Contains(got, "\nnet.ipv4.ip_forward = 1\n") != nft || !strings.Contains(got, "forward=1") {
		t.Errorf("Docker's firewall backend (nftables: %v):\n%s", nft, indent(got))
	}
	t.Logf("Docker's firewall backend nftables: %v", nft)
	// A published port reaches the container via the machine's address (DNAT).
	out, err = m.ssh(t, 5*time.Minute, `docker run --rm `+hubMirror+`alpine:latest wget -q -O /dev/null https://deb.debian.org/ && echo reached; `+
		`docker run -d --name vmchamptest-web -p 18080:80 `+hubMirror+`busybox:latest sh -c 'echo served > /i.html; exec httpd -f -p 80 -h /' >/dev/null && `+
		`ip=$(ip -4 -o route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p') && sleep 1 && docker run --rm `+hubMirror+`alpine:latest wget -q -O - http://$ip:18080/i.html; `+
		`docker rm -f vmchamptest-web >/dev/null 2>&1`)
	if err != nil || !strings.Contains(out, "reached") || !strings.Contains(out, "served") {
		t.Errorf("a container with the internet, a published port: %v\n%s", err, indent(out))
	}
}
