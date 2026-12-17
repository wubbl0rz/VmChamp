package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// writeContext adds the docker context name with its docker endpoint host
// to the CLI's store in dir, as docker context create does.
func writeContext(t *testing.T, dir, name, host string) {
	sum := sha256.Sum256([]byte(name))
	d := filepath.Join(dir, "contexts", "meta", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"Name":"` + name + `","Metadata":{},"Endpoints":{"docker":{"Host":"` + host + `","SkipTLSVerify":false}}}`
	if err := os.WriteFile(filepath.Join(d, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
}

// How the user makes another engine the one of new machines: the context
// that names it, "default" for the first default socket, else the variable.
func TestSwitchCommand(t *testing.T) {
	cfg := t.TempDir()
	const (
		colima  = "unix:///Users/u/.colima/default/docker.sock"
		desktop = "unix:///Users/u/.docker/run/docker.sock"
		orb     = "unix:///Users/u/.orbstack/run/docker.sock"
	)
	writeContext(t, cfg, "colima", colima)
	writeContext(t, cfg, "desktop-linux", desktop)
	old := defaultSockets
	defaultSockets = socketsFor("darwin")
	t.Cleanup(func() { defaultSockets = old })
	exists := func(p string) bool { return p == "/Users/u/.orbstack/run/docker.sock" }
	for _, c := range []struct {
		env  map[string]string
		to   string
		want string
	}{
		{nil, colima, "docker context use colima"},
		{nil, desktop, "docker context use desktop-linux"},
		{nil, orb, "docker context use default"}, // the first default socket here
		{nil, "unix:///tmp/other.sock", "export DOCKER_HOST=unix:///tmp/other.sock"},
		{map[string]string{"DOCKER_CONTEXT": "desktop-linux"}, colima, "export DOCKER_CONTEXT=colima"},
		{map[string]string{"DOCKER_HOST": desktop}, colima, "export DOCKER_HOST=" + colima},
	} {
		getenv := func(k string) string {
			switch k {
			case "DOCKER_CONFIG":
				return cfg
			case "HOME":
				return "/Users/u"
			}
			return c.env[k]
		}
		if got := switchCommand(Endpoint{Host: c.to}, getenv, exists); got != c.want {
			t.Errorf("%v → %s: %q, want %q", c.env, c.to, got, c.want)
		}
	}
}
