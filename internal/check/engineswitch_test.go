package check

import (
	"context"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// No test asks the engines of the host it runs on (a Mac's Colima, …).
func init() {
	otherEngines = func(context.Context, engine.Endpoint) []engine.Candidate { return nil }
}

// The engine line says where vmchamp took the engine from, unless it is
// a default socket; other engines that answer get a line with the switch.
func TestEngineBriefSource(t *testing.T) {
	for _, c := range []struct {
		ep   engine.Endpoint
		want string
	}{
		{engine.Endpoint{Host: "unix:///var/run/docker.sock", Source: "default socket"}, "docker 29.1"},
		{engine.Endpoint{Host: "unix:///x.sock", Source: "docker context desktop-linux"}, "docker 29.1 · docker context desktop-linux"},
		{engine.Endpoint{Host: "unix:///x.sock", Source: "$DOCKER_HOST"}, "docker 29.1 · $DOCKER_HOST"},
		{engine.RecordedEndpoint("docker", "unix:///x.sock"), "docker 29.1 · the project settings"},
	} {
		if got := engineBrief("docker 29.1", c.ep); got != c.want {
			t.Errorf("%+v: %q, want %q", c.ep, got, c.want)
		}
	}
	others := []engine.Candidate{{Endpoint: engine.Endpoint{Host: "unix:///c.sock", Kind: "docker"}, Version: "docker 29.5.2"}}
	items := otherEngineItems(others, func(ep engine.Endpoint) string { return "docker context use colima" })
	if len(items) != 1 || items[0].Status != Info || items[0].Brief != "docker 29.5.2 answers too · docker context use colima for new machines" {
		t.Errorf("other engines: %+v", items)
	}
}
