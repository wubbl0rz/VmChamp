package plan

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// The release lines are pinned (Distro.From): a new Debian, Ubuntu LTS,
// Fedora or AlmaLinux is a code update. TestRotation reports when one is
// due: a moving tag (debian:stable-slim, ubuntu:latest, fedora:latest,
// almalinux:latest) is no longer what we pin, or a pinned image's
// os-release no longer matches its title. Opt in, it needs docker and the
// network: VMCHAMP_ROTATION=1 go test ./internal/plan -run TestRotation
// (VMCHAMP_ROTATION_ENGINE=podman for Podman). Each image is pulled anew.
func TestRotation(t *testing.T) {
	if os.Getenv("VMCHAMP_ROTATION") == "" {
		t.Skip("set VMCHAMP_ROTATION=1 (needs docker and the network)")
	}
	engine := os.Getenv("VMCHAMP_ROTATION_ENGINE")
	if engine == "" {
		engine = "docker"
	}
	cache := map[string]map[string]string{}
	osRelease := func(image string) map[string]string {
		t.Helper()
		if r, ok := cache[image]; ok {
			return r
		}
		out, err := exec.Command(engine, "run", "--rm", "--pull", "always", image, "cat", "/etc/os-release").Output()
		if err != nil {
			t.Fatalf("%s: %v", image, err)
		}
		r := map[string]string{}
		sc := bufio.NewScanner(strings.NewReader(string(out)))
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), "=")
			if !ok {
				continue
			}
			if u, err := strconv.Unquote(v); err == nil {
				v = u
			}
			r[k] = v
		}
		cache[image] = r
		return r
	}
	major := func(v string) int {
		n, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
		return n
	}

	// A moving tag against the pin of the same role.
	for _, c := range []struct {
		moving string
		d      *Distro
		key    string
	}{
		{"docker.io/library/debian:stable-slim", Debian, "VERSION_CODENAME"},
		{"docker.io/library/debian:oldstable-slim", DebianOldstable, "VERSION_CODENAME"},
		{"docker.io/library/ubuntu:latest", Ubuntu, "VERSION_ID"},
		{"docker.io/library/fedora:latest", Fedora, "VERSION_ID"},
	} {
		if got, ours := osRelease(c.moving)[c.key], osRelease(c.d.From)[c.key]; got != ours {
			t.Errorf("rotation due: %s is %s %q, %s (%s) pins %q", c.moving, c.key, got, c.d.Name, c.d.From, ours)
		}
	}
	// Ubuntu's LTS: the newest, then the two before, two years apart.
	if v := major(osRelease(Ubuntu.From)["VERSION_ID"]); major(osRelease(Ubuntu24.From)["VERSION_ID"]) != v-2 || major(osRelease(Ubuntu22.From)["VERSION_ID"]) != v-4 {
		t.Errorf("rotation due: ubuntu is %d, ubuntu24 and ubuntu22 are not the two LTS before", v)
	}
	// AlmaLinux: the newest major is ours.
	if got, newest := major(osRelease("docker.io/library/almalinux:latest")["VERSION_ID"]), major(osRelease(Alma10.From)["VERSION_ID"]); got != newest {
		t.Errorf("rotation due: almalinux:latest is %d, our newest is alma%d", got, newest)
	}
	// The pins' titles name what the images are.
	for _, d := range []*Distro{Debian, DebianOldstable, Ubuntu, Ubuntu24, Ubuntu22, Fedora, Alma10, Alma9, Alma8} {
		r := osRelease(d.From)
		want := r["VERSION_ID"]
		if strings.HasPrefix(d.Name, "alma") {
			want = strconv.Itoa(major(want))
		}
		if !strings.Contains(d.Title, " "+want+" ") && !strings.HasSuffix(d.Title, " "+want) {
			t.Errorf("%s: title %q lacks the version %s", d.Name, d.Title, want)
		}
		if c := r["VERSION_CODENAME"]; c != "" && !strings.Contains(d.Title, "("+c+")") {
			t.Errorf("%s: title %q lacks the codename %s", d.Name, d.Title, c)
		}
	}
}
