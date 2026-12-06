package engine

import (
	"context"
	"os"
	"strings"

	docker "github.com/fsouza/go-dockerclient"
)

// Read-only inspection for vmchamp status: nothing here downloads, starts
// or creates anything.

// HostEndpoint is the host's engine NewClient would connect to (see
// ResolveEndpoint, UseEndpoint).
func HostEndpoint() (Endpoint, error) { return hostEndpoint() }

// EngineVersion is the engine's name and version, e.g. "docker 27.3.1"
// or "podman 5.4.2", "" if it does not say.
func EngineVersion(ctx context.Context, cli *docker.Client) string {
	env, err := cli.VersionWithContext(ctx)
	if err != nil {
		return ""
	}
	return engineVersion(*env)
}

// engineVersion names the engine of a /version answer by its Components:
// Podman's has a "Podman Engine", Docker's an "Engine". Another that speaks
// the Docker API is "engine".
func engineVersion(env docker.Env) string {
	v := env.Get("Version")
	if v == "" {
		return ""
	}
	name := "engine"
	switch {
	case isPodman(env):
		name = "podman"
	case strings.Contains(env.Get("Components"), `"Engine"`):
		name = "docker"
	}
	return name + " " + v
}

// isPodman tells whether a /version answer is Podman's (its Docker API).
func isPodman(env docker.Env) bool {
	return strings.Contains(strings.ToLower(env.Get("Components")), "podman")
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
