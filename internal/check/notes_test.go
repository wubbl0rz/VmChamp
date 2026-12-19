package check

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// A slow engine: status says the notes were not checked instead of
// leaving them out (nightly3-F1: under load no tun error, no word).
func TestEngineNotesLate(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_ping"):
			w.Write([]byte("OK"))
		case strings.HasSuffix(p, "/info"):
			<-release
			json.NewEncoder(w).Encode(map[string]any{"OSType": "linux"})
		default:
			json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("VMCHAMP_ENGINE", "")
	start := time.Now()
	items := engineNoteItems(&Env{Ctx: context.Background(), Backend: engine.BackendContainer})
	if took := time.Since(start); took > engineTimeout+time.Second {
		t.Errorf("took %v, want about %v", took, engineTimeout)
	}
	if len(items) != 1 || items[0].Status != Warn || items[0].Label != "engine checks" ||
		!strings.Contains(items[0].Detail, "/dev/net/tun") || !strings.Contains(items[0].Detail, "did not answer in time") {
		t.Errorf("late engine: %+v", items)
	}
	if its := noteItems(engine.EngineNotes{}, errors.New("asking the engine about itself: EOF"), engine.BackendContainer, false); len(its) != 1 ||
		!strings.Contains(its[0].Detail, "not checked · asking the engine about itself: EOF") {
		t.Errorf("failed info: %+v", its)
	}
	if its := noteItems(engine.EngineNotes{Tun: "missing", TunHint: "sudo modprobe tun"}, nil, engine.BackendVM, true); len(its) != 1 || its[0].Status != Warn {
		t.Errorf("tun on a vm project: %+v", its)
	}
}
