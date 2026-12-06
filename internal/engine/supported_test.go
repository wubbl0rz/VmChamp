package engine

import (
	"archive/tar"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Container machines run on rootful Docker and rootless Podman of this
// host; every other engine is refused with what to use instead.
func TestEngineRefusal(t *testing.T) {
	for _, c := range []struct {
		name string
		k    engineKind
		want string // "" taken
	}{
		{"rootful Docker", engineKind{}, ""},
		{"rootless Podman", engineKind{podman: true, rootless: true}, ""},
		{"rootless Podman, its userns options", engineKind{podman: true, rootless: true, usernsRemap: true}, ""},
		{"rootless Docker", engineKind{rootless: true}, "rootless Docker is not supported"},
		{"userns-remap", engineKind{usernsRemap: true}, "userns-remap is not supported"},
		{"rootful Podman", engineKind{podman: true}, "rootful Podman is not supported"},
		{"elsewhere", engineKind{elsewhere: "docker-desktop", otherKernel: true}, `another host or in a VM of its own (it is "docker-desktop"`},
		{"rootless Podman elsewhere", engineKind{podman: true, rootless: true, elsewhere: "colima", otherKernel: true}, "another host"},
		{"elsewhere on this kernel (sharesFiles tells)", engineKind{elsewhere: "outer"}, ""},
		{"cgroup v1", engineKind{cgroup1: true}, "no cgroup v2"},
	} {
		err := engineRefusal(c.k)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// Each refusal says what to use instead.
	for _, k := range []engineKind{{rootless: true}, {usernsRemap: true}, {podman: true}, {elsewhere: "x", otherKernel: true}, {cgroup1: true}} {
		if err := engineRefusal(k); err == nil || !strings.Contains(err.Error(), "use") {
			t.Errorf("%+v: no way out: %v", k, err)
		}
	}
	if err := engineRefusal(engineKind{podman: true}); !strings.Contains(err.Error(), PodmanSocketUnit) {
		t.Errorf("rootful Podman: %v", err)
	}
	// dockerConfig refuses them too.
	if _, err := dockerConfig(UpOptions{Name: "n", Image: "i"}, engineKind{podman: true, seccomp: "/p", boot: "b"}); err == nil {
		t.Error("dockerConfig took rootful Podman")
	}
}

// An engine that says it runs on another host is elsewhere; one that
// does not say, or says this host, is here.
func TestElsewhereOf(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux refuses an engine elsewhere")
	}
	h := thisHostName()
	if h == "" {
		t.Skip("no host name")
	}
	if got := elsewhereOf(h); got != "" {
		t.Errorf("this host: %q", got)
	}
	if got := elsewhereOf(""); got != "" {
		t.Errorf("unknown: %q", got)
	}
	if got := elsewhereOf(h + "-not"); got != h+"-not" {
		t.Errorf("another: %q", got)
	}
}

// infoEngine is a fake engine (DOCKER_HOST) whose info says name and
// security, Podman if podman.
func infoEngine(t *testing.T, name string, podman bool, security ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_ping"):
			w.Write([]byte("OK"))
		case strings.HasSuffix(p, "/version") && podman:
			json.NewEncoder(w).Encode(map[string]any{"Version": "5.4.2", "Components": []map[string]string{{"Name": "Podman Engine", "Version": "5.4.2"}}})
		case strings.HasSuffix(p, "/version"):
			json.NewEncoder(w).Encode(map[string]any{"Version": "29.1.0", "Components": []map[string]string{{"Name": "Engine", "Version": "29.1.0"}}})
		case strings.HasSuffix(p, "/info"):
			kernel := "" // this host's: not looked at
			if name != thisHostName() {
				kernel = "0.0.0-another"
			}
			json.NewEncoder(w).Encode(map[string]any{"ID": "E1", "Name": name, "KernelVersion": kernel, "DockerRootDir": "/r", "SecurityOptions": security})
		default:
			http.Error(w, "no", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return "tcp://" + strings.TrimPrefix(srv.URL, "http://")
}

// setup offers no engine container machines cannot run on: with only
// such one, EngineCandidates says why; start refuses it before any
// build (CheckEngine).
func TestEngineCandidatesRefused(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux")
	}
	here := thisHostName()
	for _, c := range []struct {
		name, host string
		podman     bool
		security   []string
		want       string
	}{
		{"rootful Podman", here, true, nil, "rootful Podman"},
		{"elsewhere", "docker-desktop", false, nil, "another host"},
		{"rootless Docker", here, false, []string{"name=rootless"}, "rootless Docker"},
	} {
		t.Run(c.name, func(t *testing.T) {
			freshClients(t)
			noConfig(t)
			t.Setenv("DOCKER_HOST", infoEngine(t, c.host, c.podman, c.security...))
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cs, err := EngineCandidates(ctx)
			if len(cs) != 0 || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("candidates %+v, %v", cs, err)
			}
			if err := CheckEngine(ctx); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "engine tcp://") {
				t.Errorf("CheckEngine: %v", err)
			}
		})
	}
	// Rootless Podman here is offered and taken.
	freshClients(t)
	noConfig(t)
	t.Setenv("DOCKER_HOST", infoEngine(t, here, true, "name=rootless"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if cs, err := EngineCandidates(ctx); len(cs) != 1 || err != nil || cs[0].Kind != KindPodman || !cs[0].Rootless {
		t.Errorf("rootless Podman: %+v %v", cs, err)
	}
	if err := CheckEngine(ctx); err != nil {
		t.Errorf("rootless Podman: %v", err)
	}
}

// probeEngine is a fake engine elsewhere on this kernel (named
// "outer", docker-outside-of-docker): its containers' bind mounts read
// from root+source, so root "" sees this host's files, another root not.
func probeEngine(t *testing.T, root string) string {
	t.Helper()
	var mu sync.Mutex
	mounts := map[string]string{} // target: source
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_ping"):
			w.Write([]byte("OK"))
		case strings.HasSuffix(p, "/version"):
			json.NewEncoder(w).Encode(map[string]any{"Version": "29.1.0", "Components": []map[string]string{{"Name": "Engine", "Version": "29.1.0"}}})
		case strings.HasSuffix(p, "/info"):
			json.NewEncoder(w).Encode(map[string]any{"ID": "E1", "Name": "outer", "DockerRootDir": "/r"})
		case strings.HasSuffix(p, "/images/json"):
			json.NewEncoder(w).Encode([]map[string]any{{"Id": "sha256:img"}})
		case strings.HasSuffix(p, "/containers/create"):
			var c struct {
				HostConfig struct {
					Mounts []struct{ Source, Target string }
				}
			}
			json.NewDecoder(r.Body).Decode(&c)
			mu.Lock()
			defer mu.Unlock()
			for _, m := range c.HostConfig.Mounts {
				if _, err := os.Stat(root + m.Source); err != nil {
					http.Error(w, "bind source path does not exist: "+m.Source, http.StatusBadRequest)
					return
				}
				mounts[m.Target] = root + m.Source
			}
			json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		case strings.HasSuffix(p, "/archive"):
			path := r.URL.Query().Get("path")
			mu.Lock()
			src := mounts[filepath.Dir(path)]
			mu.Unlock()
			b, err := os.ReadFile(filepath.Join(src, filepath.Base(path)))
			if src == "" || err != nil {
				http.Error(w, "no such file", http.StatusNotFound)
				return
			}
			tw := tar.NewWriter(w)
			tw.WriteHeader(&tar.Header{Name: filepath.Base(path), Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
			tw.Write(b)
			tw.Close()
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "no", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return "tcp://" + strings.TrimPrefix(srv.URL, "http://")
}

// An engine elsewhere on this kernel is taken if it sees the machine's
// dirs at the same paths (docker-outside-of-docker), refused if it
// sees other files there or none; the marker goes again.
func TestSharesFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux")
	}
	homes, proj := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module x\n"), 0o644)
	os.WriteFile(filepath.Join(proj, "big"), make([]byte, 100<<10), 0o644)
	if name, b, ok := smallestFile(proj); !ok || name != "go.mod" || string(b) != "module x\n" {
		t.Errorf("smallestFile: %q %q %v", name, b, ok)
	}
	// Another root with the same paths: the homes' dir without the
	// marker, the project with other files.
	other, other2 := t.TempDir(), t.TempDir()
	os.MkdirAll(other+homes, 0o755)
	os.MkdirAll(other+proj, 0o755)
	os.WriteFile(other+proj+"/go.mod", []byte("module y\n"), 0o644)
	// One that sees the homes but another project.
	os.MkdirAll(other2+filepath.Dir(homes), 0o755)
	os.Symlink(homes, other2+homes)
	os.MkdirAll(other2+proj, 0o755)
	os.WriteFile(other2+proj+"/go.mod", []byte("module z\n"), 0o644)
	for _, c := range []struct {
		name, root string
		dirs       []string
		want       string // "" taken
	}{
		{"same files", "", []string{homes, proj}, ""},
		{"no project", "", []string{homes}, ""},
		{"other files", other, []string{homes, proj}, "does not see " + homes},
		{"other project", other2, []string{homes, proj}, "does not see " + proj},
		{"no such dirs there", t.TempDir(), []string{homes, proj}, "bind source path does not exist"},
	} {
		t.Run(c.name, func(t *testing.T) {
			freshClients(t)
			noConfig(t)
			t.Setenv("DOCKER_HOST", probeEngine(t, c.root))
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := CheckEngine(ctx, c.dirs...)
			switch {
			case c.want == "" && err != nil:
				t.Errorf("refused: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "same paths")):
				t.Errorf("%v, want %q", err, c.want)
			}
			if es, _ := os.ReadDir(homes); len(es) != 0 {
				t.Errorf("left in the homes' dir: %v", es)
			}
		})
	}
}
