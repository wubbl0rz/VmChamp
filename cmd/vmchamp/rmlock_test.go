package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// rm of one container machine removes its custom layer images without the
// host engine's lock: a start holding it while it builds a base (minutes on
// a cold cache) does not hold rm up (nightly-F1).
func TestRmCustomImagesNoEngineLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("VMCHAMP_ENGINE", "")
	p := project.Scratch("rmlock")
	tag := plan.LayerRepo + ":custom-rmlock"
	deleted := make(chan string, 4)
	sock := filepath.Join(engineSockDir(t), "e.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(path, "/info"):
			fmt.Fprint(w, `{"ID":"rmlock-engine","Name":"h","DockerRootDir":"/var/lib/docker","SecurityOptions":[]}`)
		case strings.HasSuffix(path, "/version"):
			fmt.Fprint(w, `{"Version":"29.1.0","Components":[{"Name":"Engine","Version":"29.1.0"}]}`)
		case strings.HasSuffix(path, "/images/json"):
			fmt.Fprintf(w, `[{"Id":"sha256:1","RepoTags":[%q],"Labels":{%q:%q}}]`, tag, plan.CustomOwnerLabel, p.Key())
		case r.Method == http.MethodDelete && strings.Contains(path, "/images/"):
			deleted <- path
			fmt.Fprint(w, `[]`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"no such thing"}`)
		}
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	defer engine.UseEndpoint(engine.Endpoint{Host: "unix://" + sock, Source: "$DOCKER_HOST", Kind: engine.KindDocker})()

	// Another run holds the host engine's lock (a start building a base).
	cli, err := engine.NewClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := engine.LockHost(context.Background(), io.Discard, cli)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task := ui.NewTask("rmlock", time.Now())
	t0 := time.Now()
	removeCustomImages(ctx, task, p)
	task.Stop()
	select {
	case path := <-deleted:
		if !strings.Contains(path, "custom-rmlock") {
			t.Errorf("removed %s", path)
		}
	default:
		t.Fatalf("the custom layer image was not removed while the engine lock was held (%s)", time.Since(t0).Round(time.Millisecond))
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("removeCustomImages took %s: it waited for the engine lock", d)
	}
}

// rm takes the machine's own lock: it waits while a start or stop of the
// same machine holds it, and removes the lock file after.
func TestRmMachineLock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("rmmlock")
	saveAs(t, p)
	settingsPath, _ := p.SettingsFile()
	task := ui.NewTask("x", time.Now())
	unlock, err := lockMachine(context.Background(), task, p)
	task.Stop()
	if err != nil {
		t.Fatal(err)
	}
	const hold = 700 * time.Millisecond
	time.AfterFunc(hold, unlock)
	t0 := time.Now()
	if out, errOut, code := runMain(t, "rm", "--yes", "-m", "rmmlock"); code != 0 {
		skipNoEngine(t, errOut)
		t.Fatalf("rm: %d %q %q", code, out, errOut)
	}
	if d := time.Since(t0); d < hold {
		t.Errorf("rm took %s while the machine lock was held for %s", d, hold)
	}
	if _, err := os.Stat(settingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("settings kept: %v", err)
	}
	lock, _ := p.MachineLockFile()
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("machine lock file kept: %v", err)
	}
}
