//go:build vmlive

package e2e

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

var helloRe = regexp.MustCompile(`Hello (from Docker!|Podman World)`)

// podmanRefused is the keyword of why start refuses the feature podman
// on backend b with distro d before any build, "" if it does not: on a
// rootless Podman engine (settings.NestedContainersMisfit: "rootless"),
// and alma8 in a container machine (the feature's requires: unfit,
// "alma8"). The wording: internal/settings/rootlesspodman_test.go,
// internal/guest/requires_test.go.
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

// podmanRefusal: start of m (features with podman) is refused (exit 1,
// error: naming podman and want, podmanRefused's keyword), before any
// build: no machine made.
func podmanRefusal(t *testing.T, m *machine, want string) {
	t.Helper()
	out, err := m.run(t, time.Minute, "start", "--detach")
	// alma8 on rootless Podman: either refusal will do (the unfit one
	// comes first).
	if !refusedErr(out, err) || !hasWords(out, "podman") || !(hasWords(out, want) || m.distro.Name == "alma8" && hasWords(out, "alma8")) {
		t.Errorf("start not refused (want exit 1, error: naming podman and %q): %v\n%s", want, err, indent(out))
	}
	if st := m.statusJSON(t); st.State != "none" {
		t.Errorf("a machine (%s) after the refused start", st.State)
	}
}

// podmanChecks is the feature podman in m (running, the probe in
// /work): rootless Podman as the user, without sudo; podman run of
// hello-world, a container as root of its user namespace that reads
// /work and reaches the internet; the storage on the machine's own disk
// (plan.PodmanStorageDir), nothing in the home; subordinate ids for the
// user; newuidmap without the setuid bit; the API socket enabled for
// the user. Without the feature docker no docker command (no
// podman-docker: it clashes with the feature docker). On docker and
// podman the storage dir is a volume of the machine's: its name, for
// the check after rm.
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
	out, err = m.ssh(t, 5*time.Minute, "podman run --rm hello-world 2>&1")
	if err != nil || !helloRe.MatchString(out) {
		t.Errorf("podman run --rm hello-world: %v\n%s", err, indent(out))
	}
	t.Logf("podman run --rm hello-world: %v", time.Since(t1).Round(100*time.Millisecond))
	if !withDocker {
		if out, err := m.ssh(t, sshTimeout, "command -v docker"); err == nil {
			t.Errorf("a docker command with podman alone: %s", out)
		}
	}
	out, err = m.ssh(t, 5*time.Minute, "podman run --rm -v /work:/w:ro docker.io/library/alpine:latest sh -c 'id -u; ls /w; wget -q -O /dev/null https://deb.debian.org/ && echo reached' 2>&1")
	if err != nil || !regexp.MustCompile(`(?m)^0$`).MatchString(out) || !regexp.MustCompile(`(?m)^probe$`).MatchString(out) || !strings.Contains(out, "reached") {
		t.Errorf("a container with /work and the internet: %v\n%s", err, indent(out))
	}
	if out, err := m.ssh(t, sshTimeout, "ls -d ~/.local/share/containers/storage 2>&1"); err == nil {
		t.Errorf("Podman's storage in the home: %s", out)
	}
	return vol
}

// dockerChecks is the feature docker in m (a vm, with podman too): both
// installed (podman brings no docker command of its own, so no package
// clash), docker is Docker's (client and server, no Podman in them:
// podman-docker's says "Podman Engine"), docker run of hello-world
// works (rootful Docker through its group); Docker's docker0 is
// 10.123.0.1/24 (its daemon.json) and a compose-style network is in
// 10.123.0.0/16; its firewall backend is nftables where the kernel has
// no xt_addrtype, else Docker's default; a container reaches the
// internet and a published port.
func dockerChecks(t *testing.T, m *machine) {
	if out, err := m.ssh(t, time.Minute, "docker version 2>&1"); err != nil || strings.Contains(out, "Podman") || !strings.Contains(out, "Server:") {
		t.Errorf("docker version: %v\n%s", err, indent(out))
	}
	t1 := time.Now()
	out, err := m.ssh(t, 5*time.Minute, "docker run --rm hello-world 2>&1")
	if err != nil || !helloRe.MatchString(out) {
		t.Errorf("docker run --rm hello-world: %v\n%s", err, indent(out))
	}
	t.Logf("docker run --rm hello-world: %v", time.Since(t1).Round(100*time.Millisecond))
	// dockerd may start on first use (docker.socket): docker0 after.
	got := m.sh(t, "docker network create vmchamptest >/dev/null && docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}' vmchamptest; docker network rm vmchamptest >/dev/null; ip -4 -o addr show docker0; cat /etc/docker/daemon.json")
	if !strings.Contains(got, "inet 10.123.0.1/24") || !strings.Contains(got, `"base": "10.123.0.0/16"`) || !strings.HasPrefix(got, "10.123.") {
		t.Errorf("docker0 and networks in 10.123.0.0/16:\n%s", indent(got))
	}
	// Docker's firewall: nftables where the kernel has no xt_addrtype
	// (EL 10.3), with vmchamp's drop-in for IPv4 forwarding; else
	// Docker's default (iptables), no drop-in.
	got = m.sh(t, `if PATH=$PATH:/usr/sbin:/sbin modprobe -n -q xt_addrtype; then echo addrtype; fi; grep -o '"firewall-backend": "[a-z]*"' /etc/docker/daemon.json; cat /etc/sysctl.d/90-vmchamp-docker.conf 2>/dev/null; echo forward=$(cat /proc/sys/net/ipv4/ip_forward)`)
	nft := !strings.HasPrefix(got, "addrtype\n")
	if strings.Contains(got, `"firewall-backend": "nftables"`) != nft || strings.Contains(got, "\nnet.ipv4.ip_forward = 1\n") != nft || !strings.Contains(got, "forward=1") {
		t.Errorf("Docker's firewall backend (nftables: %v):\n%s", nft, indent(got))
	}
	t.Logf("Docker's firewall backend nftables: %v", nft)
	// A container reaches the internet, and a published port (-p) the
	// container, through the machine's address (Docker's DNAT).
	out, err = m.ssh(t, 5*time.Minute, `docker run --rm alpine:latest wget -q -O /dev/null https://deb.debian.org/ && echo reached; `+
		`docker run -d --name vmchamptest-web -p 18080:80 busybox:latest sh -c 'echo served > /i.html; exec httpd -f -p 80 -h /' >/dev/null && `+
		`ip=$(ip -4 -o route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p') && sleep 1 && docker run --rm alpine:latest wget -q -O - http://$ip:18080/i.html; `+
		`docker rm -f vmchamptest-web >/dev/null 2>&1`)
	if err != nil || !strings.Contains(out, "reached") || !strings.Contains(out, "served") {
		t.Errorf("a container with the internet, a published port: %v\n%s", err, indent(out))
	}
}
