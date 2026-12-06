package engine

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	docker "github.com/fsouza/go-dockerclient"
)

// The limits of a container machine follow the host at each start: its
// memory limit is containerMemMiB of the host's memory now, so a host
// with more (or less) RAM than when the machine was made changes it in
// place; pids containerPids. Nothing changes where all is as it should
// be, and the memory stays where the engine cannot limit it now.
func TestLimitsUpdate(t *testing.T) {
	const gib = int64(1) << 30
	pids := int64(containerPids)
	made := func(total int64) *docker.HostConfig {
		c, err := dockerConfig(UpOptions{Name: "n", Image: "i", Network: NetAll}, engineKind{seccomp: "{}", boot: "b", memTotal: total, memLimit: true})
		if err != nil {
			t.Fatal(err)
		}
		return c.HostConfig
	}
	k16 := engineKind{memTotal: 16 * gib, memLimit: true}
	if up := limitsUpdate(made(16*gib), k16); up != nil {
		t.Errorf("made on this host: %v", up)
	}
	// The host got more RAM (a fake host memory: 32 GiB, the machine was
	// made on 16).
	k32 := engineKind{memTotal: 32 * gib, memLimit: true}
	want := map[string]int64{"Memory": 30 * gib, "MemorySwap": 60 * gib}
	if up := limitsUpdate(made(16*gib), k32); !maps.Equal(up, want) {
		t.Errorf("more RAM: %v, want %v", up, want)
	}
	// Less.
	want = map[string]int64{"Memory": 6 * gib, "MemorySwap": 12 * gib}
	if up := limitsUpdate(made(16*gib), engineKind{memTotal: 8 * gib, memLimit: true}); !maps.Equal(up, want) {
		t.Errorf("less RAM: %v, want %v", up, want)
	}
	// The engine's own swap (another value) is set as well.
	hc := made(16 * gib)
	hc.MemorySwap = -1
	if up := limitsUpdate(hc, k16); !maps.Equal(up, map[string]int64{"Memory": 14 * gib, "MemorySwap": 28 * gib}) {
		t.Errorf("swap unlimited: %v", up)
	}
	// No memory controller now, or no host memory known: the memory as
	// it is; the pids always.
	hc = made(16 * gib)
	hc.PidsLimit = nil
	for _, k := range []engineKind{{memTotal: 32 * gib}, {memLimit: true}} {
		if up := limitsUpdate(hc, k); !maps.Equal(up, map[string]int64{"PidsLimit": pids}) {
			t.Errorf("%+v: %v", k, up)
		}
	}
	if up := limitsUpdate(nil, k16); !maps.Equal(up, map[string]int64{"Memory": 14 * gib, "MemorySwap": 28 * gib, "PidsLimit": pids}) {
		t.Errorf("no host config: %v", up)
	}
}

// followHost posts only the limits that change to the engine's update
// API (Docker's and Podman's compatible one), none if nothing does; an
// error of the engine says what it said.
func TestFollowHost(t *testing.T) {
	const gib = int64(1) << 30
	var mu sync.Mutex
	var posts []string
	var bodies []map[string]int64
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		posts = append(posts, r.Method+" "+r.URL.Path)
		var b map[string]int64
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &b); err != nil {
			t.Errorf("body %q: %v", data, err)
		}
		bodies = append(bodies, b)
		if fail {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"message":"Minimum memory limit allowed is 6MB"}`)
			return
		}
		io.WriteString(w, `{"Warnings":null}`)
	}))
	defer srv.Close()
	cli, err := docker.NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pids := int64(containerPids)
	hc := &docker.HostConfig{Memory: 14 * gib, MemorySwap: 28 * gib, PidsLimit: &pids}
	if err := followHost(ctx, cli, "vmchamp-a", hc, engineKind{memTotal: 16 * gib, memLimit: true}); err != nil || len(posts) != 0 {
		t.Fatalf("nothing to change: %v %v", err, posts)
	}
	if err := followHost(ctx, cli, "vmchamp-a", hc, engineKind{memTotal: 32 * gib, memLimit: true}); err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || posts[0] != "POST /containers/vmchamp-a/update" ||
		!maps.Equal(bodies[0], map[string]int64{"Memory": 30 * gib, "MemorySwap": 60 * gib}) {
		t.Errorf("posts %v, bodies %v", posts, bodies)
	}
	fail = true
	err = followHost(ctx, cli, "vmchamp-a", hc, engineKind{memTotal: 8 * gib, memLimit: true})
	if err == nil || !strings.Contains(err.Error(), "Minimum memory limit") {
		t.Errorf("an engine's refusal: %v", err)
	}
}
