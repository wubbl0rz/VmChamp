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
		"vncviewer": "#!/bin/sh\necho TigerVNC " + v + "\n",
		"VERSIONS":  "tigervnc " + v + " sha256:00\nfltk 1.3.11 sha256:00\n",
	}
}

// The order: VMCHAMP_VNCVIEWER, the embedded one, the host's vncviewer.
func TestViewerOrder(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "myviewer")
	os.WriteFile(envFile, []byte("#!/bin/sh\n"), 0o755)
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "VMCHAMP_VNCVIEWER" {
				return v
			}
			return ""
		}
	}
	embedded := func() (viewerTool, bool) {
		return viewerTool{path: "/cache/viewer/abc/vncviewer", source: SourceEmbedded, version: "1.16.2"}, true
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
		errHas    string
	}{
		{"env", env(envFile), embedCalled, host, envFile, SourceEnv, ""},
		{"env missing", env("/nonexistent/vncviewer"), embedCalled, host, "/nonexistent/vncviewer", SourceEnv, "VMCHAMP_VNCVIEWER=/nonexistent/vncviewer: no such file"},
		{"embedded before host", env(""), embedded, host, "/cache/viewer/abc/vncviewer", SourceEmbedded, ""},
		{"host", env(""), noEmbedded, host, "/usr/bin/vncviewer", SourceHost, ""},
		{"none", env(""), noEmbedded, noHost, "", "", "apt install tigervnc-viewer"},
	} {
		got := viewerFrom(c.getenv, c.embedded, c.look)
		if got.path != c.path || got.source != c.src {
			t.Errorf("%s: %+v, want %s (%s)", c.name, got, c.path, c.src)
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
// vncviewer executable; a new one prunes the old.
func TestViewerExtract(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := filepath.Join(t.TempDir(), "viewer")
	b := fakeBundle(t, viewerFiles("1.16.2"), nil)
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	for n, mode := range map[string]os.FileMode{"vncviewer": 0o755, "VERSIONS": 0o644, ".": 0o755} {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %v", n, fi.Mode(), err, mode)
		}
	}
	v := viewerIn(dir, b)
	if v.path != filepath.Join(dir, "vncviewer") || v.version != "1.16.2" || v.source != SourceEmbedded {
		t.Errorf("viewerIn: %+v", v)
	}

	b2 := fakeBundle(t, viewerFiles("1.17.0"), nil)
	dir2, err := extractVMAssets(base, b2)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(entries(t, base), " "), ".lock "+filepath.Base(dir2)+" "+filepath.Base(dir2)+".lock"; got != want {
		t.Errorf("left %s, want %s", got, want)
	}
}

// A bundle whose vncviewer is not what SHA256SUMS says is refused and
// leaves nothing behind.
func TestViewerExtractRefused(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	files := viewerFiles("1.16.2")
	sums := map[string]string{"vncviewer": strings.Repeat("0", 64), "VERSIONS": strings.Repeat("0", 64)}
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
	b := fakeBundle(t, viewerFiles("1.16.2"), nil)
	old := viewerBundle
	viewerBundle = b
	t.Cleanup(func() { viewerBundle = old })
	v, ok := lookViewer()
	if !ok || v.err != nil || v.version != "1.16.2" || v.source != SourceEmbedded || !strings.HasSuffix(v.path, "/vncviewer") {
		t.Fatalf("%+v %v", v, ok)
	}
	if _, err := os.Stat(filepath.Dir(v.path)); !os.IsNotExist(err) {
		t.Errorf("extracted: %v", err)
	}
}

func TestParseViewerVersion(t *testing.T) {
	for in, want := range map[string]string{
		"tigervnc 1.16.2 sha256:ab\nfltk 1.3.11\n": "1.16.2",
		"fltk 1.3.11\ntigervnc v1.17.0\n":          "1.17.0",
		"qemu 11.1.4\n":                            "",
		"":                                         "",
	} {
		if got := parseViewerVersion(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
