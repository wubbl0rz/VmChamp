package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func existsIn(paths ...string) func(string) bool {
	return func(p string) bool {
		for _, q := range paths {
			if p == q {
				return true
			}
		}
		return false
	}
}

func TestResolveEndpointOrder(t *testing.T) {
	linuxTexts(t)
	home := t.TempDir()
	for _, c := range []struct {
		name   string
		env    map[string]string
		exists []string
		want   string
	}{
		{"VMCHAMP_ENGINE names no engine", map[string]string{"VMCHAMP_ENGINE": "unix:///a.sock", "DOCKER_HOST": "unix:///b.sock"}, nil, "unix:///b.sock"},
		{"DOCKER_HOST", map[string]string{"DOCKER_HOST": "tcp://h:2375", "DOCKER_CONTEXT": "x"}, nil, "tcp://h:2375"},
		{"docker socket first", map[string]string{"HOME": home, "XDG_RUNTIME_DIR": "/run/user/1"},
			[]string{"/var/run/docker.sock", "/run/user/1/podman/podman.sock"}, "unix:///var/run/docker.sock"},
		{"docker desktop", map[string]string{"HOME": home},
			[]string{filepath.Join(home, ".docker/run/docker.sock")}, "unix://" + filepath.Join(home, ".docker/run/docker.sock")},
		{"rootless podman", map[string]string{"HOME": home, "XDG_RUNTIME_DIR": "/run/user/1"},
			[]string{"/run/user/1/podman/podman.sock", "/run/podman/podman.sock"}, "unix:///run/user/1/podman/podman.sock"},
		{"no XDG_RUNTIME_DIR", map[string]string{"HOME": home},
			[]string{"/podman/podman.sock", "/run/podman/podman.sock"}, "unix:///run/podman/podman.sock"},
		{"default context", map[string]string{"HOME": home, "DOCKER_CONTEXT": "default"},
			[]string{"/var/run/docker.sock"}, "unix:///var/run/docker.sock"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ep, err := ResolveEndpoint(env(c.env), existsIn(c.exists...))
			if err != nil || ep.Host != c.want {
				t.Errorf("got %+v %v, want %s", ep, err, c.want)
			}
		})
	}
}

func TestResolveEndpointNone(t *testing.T) {
	_, err := ResolveEndpoint(env(map[string]string{"HOME": t.TempDir()}), existsIn())
	if err == nil || !strings.Contains(err.Error(), "no container engine") {
		t.Errorf("err = %v", err)
	}
}

// An engine over TLS is on another host: refused.
func TestResolveEndpointTLSEnv(t *testing.T) {
	ep, err := ResolveEndpoint(env(map[string]string{
		"DOCKER_HOST": "tcp://h:2376", "DOCKER_TLS_VERIFY": "1", "DOCKER_CERT_PATH": "/certs",
	}), existsIn())
	if err == nil || !strings.Contains(err.Error(), "over TLS, so on another host") {
		t.Errorf("got %+v %v", ep, err)
	}
	if ep, err := ResolveEndpoint(env(map[string]string{"DOCKER_HOST": "tcp://h:2375", "DOCKER_TLS_VERIFY": "0"}), existsIn()); err != nil || ep.Host != "tcp://h:2375" {
		t.Errorf("DOCKER_TLS_VERIFY=0: %+v %v", ep, err)
	}
}

// A context selected in config.json, read from the CLI's context store.
func TestResolveEndpointContext(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256([]byte("colima"))
	id := hex.EncodeToString(sum[:])
	write("config.json", `{"auths":{},"currentContext":"colima"}`)
	write("contexts/meta/"+id+"/meta.json",
		`{"Name":"colima","Metadata":{},"Endpoints":{"docker":{"Host":"unix:///u/.colima/default/docker.sock","SkipTLSVerify":false}}}`)

	ep, err := ResolveEndpoint(env(map[string]string{"DOCKER_CONFIG": dir}), existsIn("/var/run/docker.sock"))
	if err != nil || ep.Host != "unix:///u/.colima/default/docker.sock" || ep.Source != "docker context colima" {
		t.Errorf("got %+v %v", ep, err)
	}

	tls := filepath.Join(dir, "contexts", "tls", id, "docker")
	ep, err = ResolveEndpoint(env(map[string]string{"DOCKER_CONFIG": dir}), existsIn(filepath.Join(tls, "cert.pem")))
	if err == nil || !strings.Contains(err.Error(), "docker context colima reaches its engine over TLS") {
		t.Errorf("tls: got %+v %v", ep, err)
	}

	if _, err := ResolveEndpoint(env(map[string]string{"DOCKER_CONFIG": dir, "DOCKER_CONTEXT": "gone"}), existsIn()); err == nil {
		t.Errorf("missing context: no error")
	}
}
