package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The order: VMCHAMP_GPUVIEW, the embedded one; no host fallback.
func TestGPUViewOrder(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "mygpuview")
	os.WriteFile(envFile, []byte("#!/bin/sh\n"), 0o755)
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "VMCHAMP_GPUVIEW" {
				return v
			}
			return ""
		}
	}
	embedded := func() (viewerTool, bool) {
		return viewerTool{path: "/cache/viewer/abc/vmchamp-gpuview", source: SourceEmbedded}, true
	}
	noEmbedded := func() (viewerTool, bool) { return viewerTool{}, false }
	embedCalled := func() (viewerTool, bool) { t.Error("embedded asked though env is set"); return viewerTool{}, false }
	broken := func() (viewerTool, bool) {
		return viewerTool{source: SourceEmbedded, err: errors.New("gpu viewer: disk full")}, true
	}
	for _, c := range []struct {
		name      string
		getenv    func(string) string
		embedded  func() (viewerTool, bool)
		path, src string
		errHas    string
	}{
		{"env", env(envFile), embedCalled, envFile, SourceEnv, ""},
		{"env missing", env("/nonexistent/gpuview"), embedCalled, "/nonexistent/gpuview", SourceEnv, "VMCHAMP_GPUVIEW=/nonexistent/gpuview: no such file"},
		{"embedded", env(""), embedded, "/cache/viewer/abc/vmchamp-gpuview", SourceEmbedded, ""},
		{"broken embedded", env(""), broken, "", SourceEmbedded, "disk full"},
		{"none", env(""), noEmbedded, "", "", "VMCHAMP_GPUVIEW"},
	} {
		got := gpuViewFrom(c.getenv, c.embedded)
		if got.path != c.path || got.source != c.src {
			t.Errorf("%s: %+v, want %s (%s)", c.name, got, c.path, c.src)
		}
		if (got.err == nil) != (c.errHas == "") || got.err != nil && !strings.Contains(got.err.Error(), c.errHas) {
			t.Errorf("%s: err %v, want %q", c.name, got.err, c.errHas)
		}
	}
}

// The viewer bundle carries vmchamp-gpuview beside vncviewer: extracted
// executable; a bundle without it is an error naming VMCHAMP_GPUVIEW.
func TestGPUViewExtract(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := filepath.Join(t.TempDir(), "viewer")
	files := viewerFiles("1.16.2")
	files[gpuViewBin] = "\x7fELF gpuview\n"
	dir, err := extractVMAssets(base, fakeBundle(t, files, nil))
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, gpuViewBin))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("%s: %v %v", gpuViewBin, fi, err)
	}
	if g := gpuViewIn(dir); g.err != nil || g.path != filepath.Join(dir, gpuViewBin) || g.source != SourceEmbedded {
		t.Errorf("gpuViewIn: %+v", g)
	}

	old, err := extractVMAssets(filepath.Join(t.TempDir(), "viewer"), fakeBundle(t, viewerFiles("1.16.2"), nil))
	if err != nil {
		t.Fatal(err)
	}
	if g := gpuViewIn(old); g.err == nil || !strings.Contains(g.err.Error(), "VMCHAMP_GPUVIEW") || g.source != SourceEmbedded {
		t.Errorf("bundle without it: %+v", g)
	}
}
