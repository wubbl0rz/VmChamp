package engine

import (
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

func TestRepoDigest(t *testing.T) {
	const dg = "sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0"
	for _, tc := range []struct {
		digests []string
		ref     string
		want    string
	}{
		// Docker names Docker Hub's official images short, Podman in full.
		{[]string{"debian@" + dg}, "docker.io/library/debian:stable-slim", "docker.io/library/debian@" + dg},
		{[]string{"docker.io/library/debian@" + dg}, "docker.io/library/debian:stable-slim", "docker.io/library/debian@" + dg},
		{[]string{"cachyos/cachyos@" + dg}, "docker.io/cachyos/cachyos:latest", "docker.io/cachyos/cachyos@" + dg},
		// Another repository's digest is not this one's.
		{[]string{"other/debian@" + dg}, "docker.io/library/debian:stable-slim", ""},
		{nil, "docker.io/library/debian:stable-slim", ""},
	} {
		if got := RepoDigest(&docker.Image{RepoDigests: tc.digests}, tc.ref); got != tc.want {
			t.Errorf("%v %s: %q, want %q", tc.digests, tc.ref, got, tc.want)
		}
	}
	if RepoDigest(nil, "debian") != "" {
		t.Error("nil image")
	}
	img := &docker.Image{ID: "sha256:0123456789abcdef0123", RepoDigests: []string{"debian@" + dg}, Created: time.Now().Add(-50 * time.Hour)}
	if got := ImageAge(img, "docker.io/library/debian:stable-slim"); !strings.HasPrefix(got, dg[:19]+", created 2d ago") {
		t.Errorf("ImageAge %q", got)
	}
	img.RepoDigests = nil
	if got := ImageAge(img, "docker.io/library/debian:stable-slim"); !strings.HasPrefix(got, "sha256:0123456789ab, created") {
		t.Errorf("ImageAge without digest %q", got)
	}
}
