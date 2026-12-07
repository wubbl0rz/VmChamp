//go:build vmlive

package e2e

import (
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestPodmanFeature is the feature podman (features=podman) on each
// distro of VMCHAMP_LIVE_DISTROS and each backend: rootless Podman as
// the user, without sudo; podman run of hello-world and no docker
// command (no podman-docker: it clashes with the feature docker), a container as root of its user namespace that reads
// /work and reaches the internet; the storage on the machine's own disk
// (plan.PodmanStorageDir), nothing in the home; subordinate ids for the
// user; newuidmap without the setuid bit; the API socket enabled for
// the user; on docker and podman the storage dir a volume of the
// machine's, gone with rm. On a rootless Podman engine
// (settings.NestedContainersMisfit), and with alma8 in a container
// machine (the feature's requires: unfit), start refuses it before any
// build.
func TestPodmanFeature(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
					t.Skipf("/dev/kvm: %v", err)
				}
			} else if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			sem := make(chan struct{}, cfg.parallel)
			for _, d := range cfg.distros {
				t.Run(d.Name, func(t *testing.T) {
					t.Parallel()
					sem <- struct{}{}
					defer func() { <-sem }()
					podmanFeatureStory(t, b, d)
				})
			}
		})
	}
}

var helloRe = regexp.MustCompile(`Hello (from Docker!|Podman World)`)

func podmanFeatureStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "pod"})
	m.setSetting(t, "features", "podman")
	if b != "vm" {
		// Refused before any build: on a rootless engine
		// (settings.NestedContainersMisfit), and alma8 in a container
		// machine (the feature's requires: unfit).
		info, _ := engineCmd(b, 30*time.Second, "info", "--format", "{{json .SecurityOptions}}")
		want := ""
		switch {
		case strings.Contains(info, "rootless"):
			want = "does not fit a container machine on rootless Podman"
		case d.Name == "alma8":
			want = "not on docker with alma8: EL 8's runc and crun"
		}
		if want != "" {
			out, err := m.run(t, time.Minute, "start")
			// alma8 on rootless Podman: either refusal will do (the unfit
			// one comes first).
			if err == nil || !(strings.Contains(out, want) || d.Name == "alma8" && strings.Contains(out, "not on docker with alma8")) {
				t.Errorf("start not refused (%q): %v\n%s", want, err, indent(out))
			}
			return
		}
	}
	installProbe(t, m)
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s on %s: start with features=podman %v", d.Name, b, time.Since(t0).Round(time.Second))
	u := strings.TrimSpace(m.sh(t, "id -un"))

	// What the feature set up, as root.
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
	var vol string
	if b != "vm" {
		out, err := engineCmd(b, 30*time.Second, "inspect", "--format",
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
	if out, err := m.ssh(t, sshTimeout, "command -v docker"); err == nil {
		t.Errorf("a docker command with podman alone: %s", out)
	}
	out, err = m.ssh(t, 5*time.Minute, "podman run --rm -v /work:/w:ro docker.io/library/alpine:latest sh -c 'id -u; ls /w; wget -q -O /dev/null https://deb.debian.org/ && echo reached' 2>&1")
	if err != nil || !regexp.MustCompile(`(?m)^0$`).MatchString(out) || !regexp.MustCompile(`(?m)^probe$`).MatchString(out) || !strings.Contains(out, "reached") {
		t.Errorf("a container with /work and the internet: %v\n%s", err, indent(out))
	}
	if out, err := m.ssh(t, sshTimeout, "ls -d ~/.local/share/containers/storage 2>&1"); err == nil {
		t.Errorf("Podman's storage in the home: %s", out)
	}
	rmAndCheck(t, m)
	if vol != "" {
		if out, err := engineCmd(b, 30*time.Second, "volume", "inspect", vol); err == nil {
			t.Errorf("the storage volume %s is still there after rm:\n%s", vol, indent(out))
		}
	}
}

// TestDockerPodmanFeatures is the features docker and podman together
// in one vm machine (docker is vm only) on each distro of
// VMCHAMP_LIVE_DISTROS: both install (podman brings no docker command
// of its own, so no package clash), docker is Docker's, and docker run
// and podman run of hello-world both work, rootful Docker through its
// group, rootless Podman as the user.
func TestDockerPodmanFeatures(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	sem := make(chan struct{}, cfg.parallel)
	for _, d := range cfg.distros {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			m := newMachine(t, machineOpts{backend: "vm", distro: d, role: "dp"})
			m.setSetting(t, "features", "docker,podman")
			t0 := time.Now()
			m.start(t, buildTimeout)
			t.Logf("%s: start with features=docker,podman %v", d.Name, time.Since(t0).Round(time.Second))
			// docker is Docker's: client and server, no Podman in them
			// (podman-docker's says "Podman Engine").
			if out, err := m.ssh(t, time.Minute, "docker version 2>&1"); err != nil || strings.Contains(out, "Podman") || !strings.Contains(out, "Server:") {
				t.Errorf("docker version: %v\n%s", err, indent(out))
			}
			for _, c := range []string{"docker", "podman"} {
				t1 := time.Now()
				out, err := m.ssh(t, 5*time.Minute, c+" run --rm hello-world 2>&1")
				if err != nil || !helloRe.MatchString(out) {
					t.Errorf("%s run --rm hello-world: %v\n%s", c, err, indent(out))
				}
				t.Logf("%s run --rm hello-world: %v", c, time.Since(t1).Round(100*time.Millisecond))
			}
			rmAndCheck(t, m)
		})
	}
}
