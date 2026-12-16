package engine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// viewerBundle is the embedded viewer-<goarch>.tar.xz (tools/viewer-static:
// TigerVNC's vncviewer, static), nil when built without the viewer tag.
var viewerBundle []byte

// SourceHost: a tool found in the host's PATH.
const SourceHost = "host"

const viewerBin = "vncviewer"

// ViewerInstallHint names the packages that bring TigerVNC's viewer.
const ViewerInstallHint = "apt install tigervnc-viewer, dnf install tigervnc, pacman -S tigervnc or brew install tiger-vnc"

var errNoViewer = errors.New("no VNC viewer: this vmchamp has none built in and vncviewer is not installed · " + ViewerInstallHint + ", or set VMCHAMP_VNCVIEWER")

// ViewerTool is the vncviewer to run: $VMCHAMP_VNCVIEWER (source env),
// else the embedded one, extracted once to the cache (embedded), else the
// host's vncviewer in PATH (host). The embedded one has no TLS, RSA-AES or
// H.264: it is for the user's own Unix socket of an ssh forward. On macOS
// the host's is run from an app made for it (viewerApp).
func ViewerTool() (path, source string, err error) {
	t := viewerFrom(os.Getenv, embeddedViewer, exec.LookPath)
	if t.err == nil && t.source == SourceHost && runtime.GOOS == "darwin" {
		base, err := viewerBase()
		if err == nil {
			t.path, err = viewerApp(base, t.path)
		}
		if err != nil {
			return "", t.source, fmt.Errorf("vnc viewer: an app for %s: %w (VMCHAMP_VNCVIEWER=FILE runs FILE as it is)", t.path, err)
		}
	}
	return t.path, t.source, t.err
}

// LookViewerTool is ViewerTool without extracting anything, plus the
// version ("" when unknown: the host's or env's), for vmchamp self.
func LookViewerTool() (path, source, version string, err error) {
	t := viewerFrom(os.Getenv, lookViewer, exec.LookPath)
	return t.path, t.source, t.version, t.err
}

type viewerTool struct {
	path, source, version string
	err                   error
}

// viewerFrom picks env → embedded (called only without env; ok false when
// none is built in) → lookPath's vncviewer.
func viewerFrom(getenv func(string) string, embedded func() (viewerTool, bool), lookPath func(string) (string, error)) viewerTool {
	if p := getenv("VMCHAMP_VNCVIEWER"); p != "" {
		t := viewerTool{path: p, source: SourceEnv}
		if !project.IsFile(p) {
			t.err = fmt.Errorf("VMCHAMP_VNCVIEWER=%s: no such file", p)
		}
		return t
	}
	if t, ok := embedded(); ok {
		return t
	}
	if p, err := lookPath(viewerBin); err == nil {
		return viewerTool{path: p, source: SourceHost}
	}
	return viewerTool{err: errNoViewer}
}

var embeddedViewer = sync.OnceValues(func() (viewerTool, bool) {
	if viewerBundle == nil {
		return viewerTool{}, false
	}
	base, err := viewerBase()
	if err != nil {
		return viewerTool{source: SourceEmbedded, err: err}, true
	}
	// The lock is held until exit, so no run removes this version under us.
	dir, _, err := useVMAssets(base, viewerBundle)
	if err != nil {
		if u := errors.Unwrap(err); u != nil {
			err = u // useVMAssets says "vm assets: …"
		}
		return viewerTool{source: SourceEmbedded, err: fmt.Errorf("vnc viewer: %w", err)}, true
	}
	return viewerIn(dir, viewerBundle), true
})

func lookViewer() (viewerTool, bool) {
	if viewerBundle == nil {
		return viewerTool{}, false
	}
	base, err := viewerBase()
	if err != nil {
		return viewerTool{source: SourceEmbedded, err: err}, true
	}
	return viewerIn(bundleDir(base, viewerBundle), viewerBundle), true
}

// viewerIn is the bundle's vncviewer in dir, with its VERSIONS' tigervnc.
func viewerIn(dir string, bundle []byte) viewerTool {
	t := viewerTool{path: filepath.Join(dir, viewerBin), source: SourceEmbedded, version: unknownVersion}
	b, err := os.ReadFile(filepath.Join(dir, "VERSIONS"))
	if err != nil {
		b, _ = bundleFile(bundle, "VERSIONS")
	}
	if v := parseViewerVersion(string(b)); v != "" {
		t.version = v
	}
	return t
}

// parseViewerVersion reads the "tigervnc 1.16.2 sha256:…" line of VERSIONS.
func parseViewerVersion(s string) string {
	for line := range strings.Lines(s) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "tigervnc" {
			return strings.TrimPrefix(f[1], "v")
		}
	}
	return ""
}

// viewerBase is the cache folder of the extracted viewer bundles and of
// macOS's viewer apps (viewerApp); they are kept, locked and pruned as the
// vmassets bundles (vmassets_cache.go).
func viewerBase() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", fmt.Errorf("vnc viewer: %w", err)
	}
	return filepath.Join(cache, "viewer"), nil
}
