package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// tarOf is a tar of one entry named name, of type typ, holding body.
func tarOf(t *testing.T, typ byte, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	h := &tar.Header{Name: "shutdown", Typeflag: typ, Mode: 0o644}
	if typ == tar.TypeReg {
		h.Size = int64(len(body))
	} else {
		h.Linkname = "/etc/passwd"
	}
	if err := w.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	if typ == tar.TypeReg {
		w.Write([]byte(body))
	}
	w.Close()
	return b.Bytes()
}

// RebootedStopped against a fake engine: only a stopped container whose
// ShutdownFile is a regular file saying reboot rebooted.
func TestRebootedStopped(t *testing.T) {
	type ctr struct {
		running bool
		archive []byte // nil: no ShutdownFile
	}
	ctrs := map[string]ctr{
		"rebooted":  {archive: tarOf(t, tar.TypeReg, "reboot\n")},
		"poweroff":  {archive: tarOf(t, tar.TypeReg, "poweroff\n")},
		"halt":      {archive: tarOf(t, tar.TypeReg, "halt\n")},
		"nofile":    {},
		"running":   {running: true, archive: tarOf(t, tar.TypeReg, "reboot\n")},
		"symlink":   {archive: tarOf(t, tar.TypeSymlink, "")},
		"big":       {archive: tarOf(t, tar.TypeReg, "reboot"+strings.Repeat(" ", shutdownFileMax))},
		"truncated": {archive: tarOf(t, tar.TypeReg, "reboot\n")[:515]},
	}
	useDocker(t, engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		// /v…/containers/<name>/json or …/archive?path=…
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) < 3 || parts[len(parts)-3] != "containers" {
			http.NotFound(w, r)
			return
		}
		name, what := parts[len(parts)-2], parts[len(parts)-1]
		c, ok := ctrs[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"message":"No such container: %s"}`, name)
			return
		}
		switch what {
		case "json":
			fmt.Fprintf(w, `{"Id":%q,"State":{"Running":%t,"Status":"exited"}}`, name, c.running)
		case "archive":
			if r.URL.Query().Get("path") != plan.ShutdownFile {
				http.Error(w, "wrong path", http.StatusBadRequest)
				return
			}
			if c.archive == nil {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"Could not find the file"}`)
				return
			}
			w.Header().Set("Content-Type", "application/x-tar")
			w.Write(c.archive)
		}
	}))

	for name, want := range map[string]bool{
		"rebooted": true, "poweroff": false, "halt": false, "nofile": false,
		"running": false, "symlink": false, "big": false, "gone": false,
	} {
		got, err := DockerBackend{}.RebootedStopped(context.Background(), name)
		if err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, want)
		}
	}
	if _, err := (DockerBackend{}).RebootedStopped(context.Background(), "truncated"); err == nil {
		t.Error("truncated: no error")
	}
}

// TestDockerVMInspects: VM takes the state from inspect, not from the
// list, which Docker updates only after a stop returned.
func TestDockerVMInspects(t *testing.T) {
	useDocker(t, engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case engineMeta(w, r, dockerVersion, `{"ID":"ENG1","Name":"h"}`):
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			// The stale view: all still running.
			fmt.Fprint(w, `[{"Id":"a","Names":["/stopped"],"State":"running","Labels":{"vmchamp.machine":"true"}},`+
				`{"Id":"b","Names":["/gone"],"State":"running","Labels":{"vmchamp.machine":"true"}},`+
				`{"Id":"c","Names":["/up"],"State":"running","Labels":{"vmchamp.machine":"true"}}]`)
		case strings.HasSuffix(r.URL.Path, "/containers/stopped/json"):
			fmt.Fprint(w, `{"Id":"a","State":{"Running":false,"Status":"exited"}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/up/json"):
			fmt.Fprint(w, `{"Id":"c","State":{"Running":true,"Status":"running"}}`)
		default:
			noSuchContainer(w)
		}
	}))
	ctx := context.Background()
	for name, want := range map[string]string{"stopped": "stopped", "up": "running", "gone": "", "other": ""} {
		m, err := DockerBackend{}.VM(ctx, nil, name)
		got := ""
		if m != nil {
			got = m.State
		}
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
}
