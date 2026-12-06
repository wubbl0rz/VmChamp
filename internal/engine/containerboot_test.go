package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	docker "github.com/fsouza/go-dockerclient"
)

// fillBootVolume against a fake engine: it copies the binary, then the
// mark of a complete volume, in one archive, and only once.
func TestFillBootVolume(t *testing.T) {
	var (
		mu       sync.Mutex
		volumes  = map[string]map[string]string{}
		uploads  [][]tar.Header
		files    = map[string]bool{} // in the volume
		removed  int
		mountsOK = true
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		if i := strings.Index(path[1:], "/"); len(path) > 2 && path[1] == 'v' && path[2] >= '0' && path[2] <= '9' && i > 0 {
			path = path[i+1:]
		}
		switch {
		case r.Method == http.MethodPost && path == "/volumes/create":
			var v struct {
				Name   string
				Labels map[string]string
			}
			json.NewDecoder(r.Body).Decode(&v)
			volumes[v.Name] = v.Labels
			json.NewEncoder(w).Encode(map[string]string{"Name": v.Name})
		case r.Method == http.MethodPost && path == "/containers/create":
			var c struct {
				Image      string
				HostConfig docker.HostConfig
			}
			json.NewDecoder(r.Body).Decode(&c)
			m := c.HostConfig.Mounts
			if len(m) != 1 || m[0].Type != "volume" || m[0].Source != "vmchamp-boot-x" || m[0].Target != "/v" || m[0].ReadOnly || c.Image != "img" {
				mountsOK = false
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]string{"Id": "helper"})
		case r.Method == http.MethodHead && path == "/containers/helper/archive":
			if !files[r.URL.Query().Get("path")] {
				http.Error(w, "no such file", http.StatusNotFound)
				return
			}
			w.Header().Set("X-Docker-Container-Path-Stat", "e30=")
		case r.Method == http.MethodGet && path == "/containers/helper/archive":
			if !files[r.URL.Query().Get("path")] {
				http.Error(w, "no such file", http.StatusNotFound)
				return
			}
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			tw.WriteHeader(&tar.Header{Name: "complete", Typeflag: tar.TypeReg, Size: 3})
			tw.Write([]byte("42\n"))
			tw.Close()
			w.Write(b.Bytes())
		case r.Method == http.MethodPut && path == "/containers/helper/archive":
			tr := tar.NewReader(r.Body)
			var hs []tar.Header
			for {
				h, err := tr.Next()
				if err != nil {
					break
				}
				io.Copy(io.Discard, tr)
				hs = append(hs, *h)
				files[r.URL.Query().Get("path")+"/"+h.Name] = true
			}
			uploads = append(uploads, hs)
		case r.Method == http.MethodDelete && path == "/containers/helper":
			removed++
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cli, err := docker.NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	bin := []byte(strings.Repeat("x", 1000))
	for range 2 {
		if err := fillBootVolume(context.Background(), cli, "img", "vmchamp-boot-x", bin); err != nil {
			t.Fatal(err)
		}
	}
	if volumes["vmchamp-boot-x"][BootVolumeLabel] != "true" || !mountsOK || removed != 2 {
		t.Errorf("volumes %v, mounts ok %v, helpers removed %d", volumes, mountsOK, removed)
	}
	if len(uploads) != 1 || len(uploads[0]) != 2 {
		t.Fatalf("uploads: %+v", uploads)
	}
	b, c := uploads[0][0], uploads[0][1]
	if b.Name != "vmchamp" || b.Size != 1000 || b.Mode != 0o555 || b.Uid != 0 || c.Name != "complete" {
		t.Errorf("archive: %+v %+v", b, c)
	}
}

func TestBootVolumeName(t *testing.T) {
	a, b := bootVolumeName([]byte("a")), bootVolumeName([]byte("b"))
	if a == b || !strings.HasPrefix(a, "vmchamp-boot-") || len(a) != len("vmchamp-boot-")+16 || a != bootVolumeName([]byte("a")) {
		t.Errorf("names %s %s", a, b)
	}
}
