package engine

import (
	"strings"
	"testing"

	docker "github.com/fsouza/go-dockerclient"
)

// The engine's name comes from the Components of its /version.
func TestEngineVersion(t *testing.T) {
	for _, c := range []struct{ json, want string }{
		{`{"Version":"27.3.1","Components":[{"Name":"Engine","Version":"27.3.1"},{"Name":"containerd","Version":"1.7.22"}]}`, "docker 27.3.1"},
		{`{"Version":"5.4.2","Components":[{"Name":"Podman Engine","Version":"5.4.2"},{"Name":"Conmon","Version":"2.1.12"}]}`, "podman 5.4.2"},
		{`{"Version":"1.0"}`, "engine 1.0"},
		{`{}`, ""},
	} {
		var env docker.Env
		if err := env.Decode(strings.NewReader(c.json)); err != nil {
			t.Fatal(err)
		}
		if got := engineVersion(env); got != c.want {
			t.Errorf("%s: %q, want %q", c.json, got, c.want)
		}
	}
}
