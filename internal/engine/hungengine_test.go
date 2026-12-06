package engine

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// hungSocket is a Unix socket in dir that takes connections and never
// answers, as an engine that hangs.
func hungSocket(t *testing.T, dir, name string) string {
	t.Helper()
	sock := filepath.Join(dir, name+".sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c) // held open, never read
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	return sock
}

// ls with engines that hang: they are asked at once, so all of them
// together cost one otherEngineTimeout, not one each; the run's engine's
// machines are there, and no error (only the run's own reports one).
func TestDockerMachinesHungEngines(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	freshClients(t)
	old := otherEngineTimeout
	otherEngineTimeout = 500 * time.Millisecond
	t.Cleanup(func() { otherEngineTimeout = old })
	dir := sockDir(t)
	good := unixEngine(t, dir, "docker", "DOCKER1", false, "vmchamp-a")
	other := unixEngine(t, dir, "podman", "/srv/podman", true, "vmchamp-b")
	noConfig(t, good)
	for _, n := range []string{"h1", "h2", "h3"} {
		AddKnownEndpoints(Endpoint{Host: "unix://" + hungSocket(t, dir, n), Source: SettingsSource})
	}
	AddKnownEndpoints(Endpoint{Host: "unix://" + other, Source: SettingsSource, Kind: KindPodman})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t0 := time.Now()
	ms, err := DockerMachines(ctx)
	took := time.Since(t0)
	if err != nil || len(ms) != 2 || ms[0].Name != "vmchamp-a" || ms[1].Name != "vmchamp-b" {
		t.Errorf("machines: %+v %v", ms, err)
	}
	// One after the other they would take 1.5 s.
	if took < otherEngineTimeout || took > otherEngineTimeout+700*time.Millisecond {
		t.Errorf("took %v with three hung engines, want about one timeout (%v)", took, otherEngineTimeout)
	}
}

// quickStats: two one-shot samples quickGap apart, the first as the
// PreCPUStats; an engine that samples twice itself (no one-shot) is
// taken as it answers.
func TestQuickStats(t *testing.T) {
	freshClients(t)
	dir := sockDir(t)
	sock := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	oneShot := true
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/version"):
			fmt.Fprint(w, `{"Version":"29.1.0","ApiVersion":"1.47"}`)
		case strings.HasSuffix(r.URL.Path, "/containers/vmchamp-x/stats"):
			if r.URL.Query().Get("stream") != "false" {
				t.Errorf("stats query %q", r.URL.RawQuery)
			}
			n := calls.Add(1)
			pre := `{}`
			if !oneShot || r.URL.Query().Get("one-shot") != "true" {
				pre = `{"cpu_usage":{"total_usage":1000},"system_cpu_usage":100000}`
			}
			// 2 CPUs; per call 1000 ns of the container, 4000 of the system.
			fmt.Fprintf(w, `{"cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":2},"precpu_stats":%s,"memory_stats":{"usage":%d}}`,
				1000*(n+1), 100000+4000*n, pre, 64<<20)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := NewClientAt(ctx, Endpoint{Host: "unix://" + sock})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	s, err := quickStats(ctx, cli, "vmchamp-x")
	if err != nil || calls.Load() != 2 || time.Since(t0) < quickGap {
		t.Fatalf("one-shot: %v, %d calls in %v", err, calls.Load(), time.Since(t0))
	}
	// 1000 of 4000 ns, of 2 CPUs: 25 % of one, 25 % of the machine's 2.
	if u := containerUsage(s, 2); u.CPUPercent != 25 || u.UsedBytes != 64<<20 {
		t.Errorf("usage %+v", u)
	}
	oneShot = false
	calls.Store(0)
	if s, err := quickStats(ctx, cli, "vmchamp-x"); err != nil || calls.Load() != 1 || s.PreCPUStats.SystemCPUUsage == 0 {
		t.Errorf("without one-shot: %+v %v, %d calls", s, err, calls.Load())
	}
	if _, err := quickStats(ctx, cli, "vmchamp-gone"); err == nil {
		t.Error("no error for a container that is not there")
	}
}
