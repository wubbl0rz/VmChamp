package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

// On a Mac several engines often answer at once (Colima, OrbStack, Docker
// Desktop), and installing Docker Desktop makes its docker context the
// current one: new machines then go there. These name the others and how
// to switch.

// OtherEngines are the usable engines at the default sockets other than
// cur's daemon, each daemon once.
func OtherEngines(ctx context.Context, cur Endpoint) []Candidate {
	cs, _ := probeEngines(ctx, append([]Endpoint{cur}, defaultEndpoints()...))
	return slices.DeleteFunc(cs, func(c Candidate) bool { return SameHost(c.Host, cur.Host) || !c.Usable() })
}

// SwitchCommand is the command that makes to the engine of the next new
// machines: "docker context use colima" where a docker context names it,
// else what sets the variable that wins.
func SwitchCommand(to Endpoint) string { return switchCommand(to, os.Getenv, fileExists) }

func switchCommand(to Endpoint, getenv func(string) string, exists func(string) bool) string {
	if getenv("DOCKER_HOST") != "" {
		return "export DOCKER_HOST=" + to.Host
	}
	name := contextNaming(dockerConfigDir(getenv), to.Host)
	if ss := defaultSocketPaths(getenv, exists); name == "" && len(ss) > 0 && SameHost("unix://"+ss[0], to.Host) {
		name = "default" // the first default socket
	}
	switch {
	case name == "":
		return "export DOCKER_HOST=" + to.Host
	case getenv("DOCKER_CONTEXT") != "":
		return "export DOCKER_CONTEXT=" + name
	}
	return "docker context use " + name
}

// dockerConfigDir is the Docker CLI's config dir.
func dockerConfigDir(getenv func(string) string) string {
	if d := getenv("DOCKER_CONFIG"); d != "" {
		return d
	}
	return expandHome("~/.docker", getenv)
}

// contextNaming is the name of a docker context in configDir whose docker
// endpoint is host, "" if none.
func contextNaming(configDir, host string) string {
	metas, _ := filepath.Glob(filepath.Join(configDir, "contexts", "meta", "*", "meta.json"))
	for _, m := range metas {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		var meta struct {
			Name      string
			Endpoints map[string]struct{ Host string }
		}
		if json.Unmarshal(b, &meta) != nil || meta.Name == "" {
			continue
		}
		if h := meta.Endpoints["docker"].Host; h != "" && SameHost(h, host) {
			return meta.Name
		}
	}
	return ""
}
