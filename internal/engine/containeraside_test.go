package engine

import "testing"

// On a Mac a container runs on the kernel of the engine VM, not the host's.
func TestContainerAside(t *testing.T) {
	if got := containerAside("darwin"); got != "the kernel of the engine VM" {
		t.Errorf("darwin: %q", got)
	}
	if got := containerAside("linux"); got != "the host's kernel" {
		t.Errorf("linux: %q", got)
	}
}

func TestEngineName(t *testing.T) {
	defer func(o string) { hostOS = o }(hostOS)
	hostOS = "darwin"
	for host, want := range map[string]string{
		"unix:///Users/me/.docker/run/docker.sock":     "Docker Desktop",
		"unix:///Users/me/.colima/default/docker.sock": "Colima",
		"unix:///run/user/1000/podman/podman.sock":     "podman",
	} {
		if got := EngineName(Endpoint{Host: host}); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
	hostOS = "linux"
	if got := EngineName(Endpoint{Host: "unix:///home/me/.docker/run/docker.sock"}); got != "docker" {
		t.Errorf("linux: %q, want docker", got)
	}
}
