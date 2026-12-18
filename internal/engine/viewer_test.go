package engine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func viewerFiles(v string) map[string]string {
	return map[string]string{
		gpuViewBin: "\x7fELF gpuview\n",
		"VERSIONS": "sdl3 " + v + " sha256:00\nglib 2.90.2 sha256:00\n",
	}
}

// The order: VMCHAMP_VNCVIEWER, VMCHAMP_GPUVIEW, the embedded one (ours),
// the host's vncviewer.
func TestViewerOrder(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "myviewer")
	os.WriteFile(envFile, []byte("#!/bin/sh\n"), 0o755)
	envOf := func(name, v string) func(string) string {
		return func(k string) string {
			if k == name {
				return v
			}
			return ""
		}
	}
	env := func(v string) func(string) string { return envOf("VMCHAMP_VNCVIEWER", v) }
	embedded := func() (viewerTool, bool) {
		return viewerTool{path: "/cache/viewer/abc/vmchamp-gpuview", source: SourceEmbedded, version: "SDL 3.4.22", own: true}, true
	}
	noEmbedded := func() (viewerTool, bool) { return viewerTool{}, false }
	embedCalled := func() (viewerTool, bool) { t.Error("embedded asked though env is set"); return viewerTool{}, false }
	host := func(string) (string, error) { return "/usr/bin/vncviewer", nil }
	noHost := func(string) (string, error) { return "", errors.New("not found") }

	for _, c := range []struct {
		name      string
		getenv    func(string) string
		embedded  func() (viewerTool, bool)
		look      func(string) (string, error)
		path, src string
		own       bool
		errHas    string
	}{
		{"env", env(envFile), embedCalled, host, envFile, SourceEnv, false, ""},
		{"env missing", env("/nonexistent/vncviewer"), embedCalled, host, "/nonexistent/vncviewer", SourceEnv, false, "VMCHAMP_VNCVIEWER=/nonexistent/vncviewer: no such file"},
		{"env ours", envOf("VMCHAMP_GPUVIEW", envFile), embedCalled, host, envFile, SourceEnv, true, ""},
		{"embedded before host", env(""), embedded, host, "/cache/viewer/abc/vmchamp-gpuview", SourceEmbedded, true, ""},
		{"host", env(""), noEmbedded, host, "/usr/bin/vncviewer", SourceHost, false, ""},
		{"none", env(""), noEmbedded, noHost, "", "", false, "apt install tigervnc-viewer"},
	} {
		got := viewerFrom(c.getenv, c.embedded, c.look)
		if got.path != c.path || got.source != c.src || got.own != c.own {
			t.Errorf("%s: %+v, want %s (%s, own %v)", c.name, got, c.path, c.src, c.own)
		}
		if (got.err == nil) != (c.errHas == "") || got.err != nil && !strings.Contains(got.err.Error(), c.errHas) {
			t.Errorf("%s: err %v, want %q", c.name, got.err, c.errHas)
		}
	}
	// A broken embedded one is its error, not silently the host's.
	broken := func() (viewerTool, bool) {
		return viewerTool{source: SourceEmbedded, err: errors.New("vnc viewer: disk full")}, true
	}
	if got := viewerFrom(env(""), broken, host); got.err == nil || got.source != SourceEmbedded {
		t.Errorf("broken: %+v", got)
	}
}

// The viewer bundle is extracted once, checked against SHA256SUMS, its
// vmchamp-gpuview executable; a new one prunes the old.
func TestViewerExtract(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := filepath.Join(t.TempDir(), "viewer")
	b := fakeBundle(t, viewerFiles("3.4.22"), nil)
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	for n, mode := range map[string]os.FileMode{gpuViewBin: 0o755, "VERSIONS": 0o644, ".": 0o755} {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %v", n, fi.Mode(), err, mode)
		}
	}
	v := viewerIn(dir, b)
	if v.path != filepath.Join(dir, gpuViewBin) || v.version != "SDL 3.4.22" || v.source != SourceEmbedded || !v.own {
		t.Errorf("viewerIn: %+v", v)
	}

	b2 := fakeBundle(t, viewerFiles("3.4.24"), nil)
	dir2, err := extractVMAssets(base, b2)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(entries(t, base), " "), ".lock "+filepath.Base(dir2)+" "+filepath.Base(dir2)+".lock"; got != want {
		t.Errorf("left %s, want %s", got, want)
	}
}

// A bundle whose viewer is not what SHA256SUMS says is refused and
// leaves nothing behind.
func TestViewerExtractRefused(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	files := viewerFiles("3.4.22")
	sums := map[string]string{gpuViewBin: strings.Repeat("0", 64), "VERSIONS": strings.Repeat("0", 64)}
	base := filepath.Join(t.TempDir(), "viewer")
	if _, err := extractVMAssets(base, fakeBundle(t, files, sums)); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err %v", err)
	}
	if got := strings.Join(entries(t, base), " "); got != ".lock" {
		t.Errorf("left %s", got)
	}
}

// Before extraction the version comes from the bundle, nothing is written.
func TestLookViewerNoExtract(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	b := fakeBundle(t, viewerFiles("3.4.22"), nil)
	old := viewerBundle
	viewerBundle = b
	t.Cleanup(func() { viewerBundle = old })
	v, ok := lookViewer()
	if !ok || v.err != nil || v.version != "SDL 3.4.22" || v.source != SourceEmbedded || !strings.HasSuffix(v.path, "/"+gpuViewBin) {
		t.Fatalf("%+v %v", v, ok)
	}
	if _, err := os.Stat(filepath.Dir(v.path)); !os.IsNotExist(err) {
		t.Errorf("extracted: %v", err)
	}
}

func TestParseViewerVersion(t *testing.T) {
	for in, want := range map[string]string{
		"sdl3 3.4.22 sha256:ab\nglib 2.90.2\n": "3.4.22",
		"glib 2.90.2\nsdl3 v3.4.24\n":          "3.4.24",
		"tigervnc 1.16.2\n":                    "",
		"":                                     "",
	} {
		if got := parseViewerVersion(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
