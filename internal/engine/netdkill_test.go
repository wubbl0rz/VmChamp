package engine

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// A container whose network helper does not start is killed, not left
// running without it (dockerdesk 2026-12-17: a too long runtime dir).
func TestNetdFailKillsContainer(t *testing.T) {
	var killed atomic.Bool
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/web/kill"):
			killed.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case engineMeta(w, r, dockerVersion, ""):
		default:
			http.Error(w, "no", http.StatusInternalServerError) // info: no engine id
		}
	})
	if err := startNetdOrKill(context.Background(), cli, "web", ctrNetd{mode: NetFiltered}, false); err == nil || killed.Load() {
		t.Fatalf("a container that ran before: %v, killed %v", err, killed.Load())
	}
	if err := startNetdOrKill(context.Background(), cli, "web", ctrNetd{mode: NetFiltered}, true); err == nil {
		t.Fatal("no error")
	}
	if !killed.Load() {
		t.Error("the container was left running without its netd")
	}
}
