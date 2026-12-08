package engine

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setup's engine row: every engine that answers here, the one the user
// names first, then the default sockets', a daemon behind two sockets
// once, one that does not answer left out; one container machines
// cannot run on (rootless Docker here) with why, not left out.
// EngineCandidates (start without a record) stays the named one alone.
func TestEngineChoices(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	freshClients(t)
	dir := sockDir(t)
	dockerSock := unixEngine(t, dir, "docker", "DOCKER1", false)
	podmanSock := unixEngine(t, dir, "podman", "/home/u/storage", true)
	if err := os.MkdirAll(filepath.Join(dir, "rl"), 0o700); err != nil {
		t.Fatal(err)
	}
	rootless := filepath.Join(dir, "rl", "e.sock")
	serveEngine(t, rootless, func(w http.ResponseWriter, r *http.Request) {
		info := fmt.Sprintf(`{"ID":"RL1","Name":%q,"SecurityOptions":["name=rootless"]}`, thisHostName())
		if !engineMeta(w, r, dockerVersion, info) {
			noSuchContainer(w)
		}
	})
	link := filepath.Join(dir, "docker.sock")
	if err := os.Symlink(dockerSock, link); err != nil {
		t.Fatal(err)
	}
	noConfig(t, dockerSock, link, refusedSocket(t), rootless, podmanSock)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hosts := func(cs []Candidate) string {
		var hs []string
		for _, c := range cs {
			hs = append(hs, c.Host)
		}
		return strings.Join(hs, " ")
	}
	cs := EngineChoices(ctx)
	if got, want := hosts(cs), "unix://"+dockerSock+" unix://"+rootless+" unix://"+podmanSock; got != want {
		t.Fatalf("choices %s, want %s", got, want)
	}
	if cs[0].Refused != "" || cs[0].Kind != KindDocker || cs[0].Name() != "docker 29.1.0" {
		t.Errorf("docker: %+v", cs[0])
	}
	if !strings.HasPrefix(cs[1].Refused, "rootless Docker is not supported") {
		t.Errorf("rootless docker: %+v", cs[1])
	}
	if cs[2].Refused != "" || cs[2].Kind != KindPodman || cs[2].String() != "podman 5.4.2 (rootless) at unix://"+podmanSock || !cs[2].Caps().RootlessPodman() {
		t.Errorf("podman: %+v", cs[2])
	}

	// Named: first, and not again among the default sockets'.
	t.Setenv("DOCKER_HOST", "unix://"+podmanSock)
	cs = EngineChoices(ctx)
	if got, want := hosts(cs), "unix://"+podmanSock+" unix://"+dockerSock+" unix://"+rootless; got != want {
		t.Errorf("named: %s, want %s", got, want)
	}
	if cs, err := EngineCandidates(ctx); err != nil || hosts(cs) != "unix://"+podmanSock {
		t.Errorf("candidates, named: %+v %v", cs, err)
	}
}
