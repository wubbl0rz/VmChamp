package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A container someone paused (docker pause) is alive: the engine refuses
// to start it ("cannot start a paused container"), so Boot continues it;
// Stop continues it first, else the engine waits its whole timeout for a
// container that gets no signal.
func TestDockerPaused(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	var mu sync.Mutex
	var posts []string
	paused := true
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch p := r.URL.Path; {
		case engineMeta(w, r, dockerVersion, `{"ID":"e1","Name":"h"}`):
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/containers/vmchamp-a/json"):
			status := "running"
			if paused {
				status = "paused"
			}
			fmt.Fprintf(w, `{"Id":"x","Name":"/vmchamp-a","Config":{"Image":"img","Labels":{}},"HostConfig":{},"State":{"Status":%q,"Running":true,"Paused":%v}}`, status, paused)
		case r.Method == http.MethodPost:
			posts = append(posts, path.Base(p))
			if path.Base(p) == "unpause" {
				paused = false
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			noSuchContainer(w)
		}
	})
	useDocker(t, cli)
	ctx := context.Background()
	m := &Machine{Name: "vmchamp-a", Backend: BackendContainer, State: containerState("paused")}
	if !m.Halted() || !m.Resumable() {
		t.Fatalf("a paused container: %+v", m)
	}
	if err := (DockerBackend{}).Boot(ctx, io.Discard, m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(posts, []string{"unpause"}) {
		t.Errorf("Boot of a paused container posted %v, want unpause", posts)
	}
	mu.Lock()
	posts, paused = nil, true
	mu.Unlock()
	if err := (DockerBackend{}).Stop(ctx, io.Discard, "vmchamp-a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(posts, []string{"unpause", "stop"}) {
		t.Errorf("Stop of a paused container posted %v, want unpause, stop", posts)
	}
}
