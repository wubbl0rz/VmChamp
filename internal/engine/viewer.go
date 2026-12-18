package engine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// viewerBundle is the embedded viewer-<goarch>.tar.xz (tools/viewer-static:
// vmchamp-gpuview, vmchamp's viewer of D-Bus and VNC desktops), nil when
// built without the viewer tag.
var viewerBundle []byte

// SourceHost: a tool found in the host's PATH.
const SourceHost = "host"

const viewerBin = "vncviewer"

// ViewerInstallHint names the packages that bring TigerVNC's viewer.
const ViewerInstallHint = "apt install tigervnc-viewer, dnf install tigervnc, pacman -S tigervnc or brew install tiger-vnc"

var errNoViewer = errors.New("no VNC viewer: this vmchamp has none built in and vncviewer is not installed · " + ViewerInstallHint + ", or set VMCHAMP_VNCVIEWER")

// ViewerTool is the viewer of VNC desktops: $VMCHAMP_VNCVIEWER (source
// env, a TigerVNC-like vncviewer), else $VMCHAMP_GPUVIEW (env, ours),
// else vmchamp-gpuview of the embedded bundle, extracted once to the
// cache (embedded), else the host's vncviewer in PATH (host). own: it is
// vmchamp-gpuview (--vnc SOCKET), else a vncviewer (its options). Ours
// takes security type None only: it is for the user's own Unix socket of
// an ssh forward.
//
// On macOS the host's is run from an app made for it (viewerApp).
func ViewerTool() (path, source string, own bool, err error) {
	t := viewerFrom(os.Getenv, embeddedViewer, exec.LookPath)
	if t.err == nil && t.source == SourceHost {
		p, err := hostViewer(t.path)
		if err != nil {
			return "", t.source, false, fmt.Errorf("vnc viewer: an app for %s: %w (VMCHAMP_VNCVIEWER=FILE runs FILE as it is)", t.path, err)
		}
		t.path = p
	}
	return t.path, t.source, t.own, t.err
}

// LookViewerTool is ViewerTool without extracting anything, plus the
// version ("" when unknown), for vmchamp self.
func LookViewerTool() (path, source, version string, err error) {
	t := viewerFrom(os.Getenv, lookViewer, exec.LookPath)
	return t.path, t.source, t.version, t.err
}

type viewerTool struct {
	path, source, version string
	own                   bool // vmchamp-gpuview
	err                   error
}

// viewerFrom picks VMCHAMP_VNCVIEWER → VMCHAMP_GPUVIEW → embedded (called
// only without env; ok false when none is built in) → lookPath's
// vncviewer.
func viewerFrom(getenv func(string) string, embedded func() (viewerTool, bool), lookPath func(string) (string, error)) viewerTool {
	for _, e := range []string{"VMCHAMP_VNCVIEWER", "VMCHAMP_GPUVIEW"} {
		if p := getenv(e); p != "" {
			t := viewerTool{path: p, source: SourceEnv, own: e == "VMCHAMP_GPUVIEW"}
			if !project.IsFile(p) {
				t.err = fmt.Errorf("%s=%s: no such file", e, p)
			}
			return t
		}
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

// viewerIn is the bundle's vmchamp-gpuview in dir, its version that of
// the SDL3 in it (VERSIONS' sdl3 line).
func viewerIn(dir string, bundle []byte) viewerTool {
	t := viewerTool{path: filepath.Join(dir, gpuViewBin), source: SourceEmbedded, version: unknownVersion, own: true}
	b, err := os.ReadFile(filepath.Join(dir, "VERSIONS"))
	if err != nil {
		b, _ = bundleFile(bundle, "VERSIONS")
	}
	if v := parseViewerVersion(string(b)); v != "" {
		t.version = "SDL " + v
	}
	return t
}

// parseViewerVersion reads the "sdl3 3.4.22 sha256:…" line of VERSIONS.
func parseViewerVersion(s string) string {
	for line := range strings.Lines(s) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "sdl3" {
			return strings.TrimPrefix(f[1], "v")
		}
	}
	return ""
}

// gpuViewBin is the GPU viewer (tools/gpuview): a GPU machine's screen
// from QEMU's D-Bus display, and the viewer of VNC desktops (ViewerTool).
// It is the viewer bundle; dynamic against glibc (SDL3 inside loads the host's Wayland or X11
// and EGL; the host's Mesa imports the guest's dmabufs).
const gpuViewBin = "vmchamp-gpuview"

var errNoGPUView = errors.New("no GPU viewer: this vmchamp has no viewer bundle built in · build it with one (./build.sh), or set VMCHAMP_GPUVIEW")

// gpuViewFrom picks $VMCHAMP_GPUVIEW (source env) → embedded (called only
// without env; ok false when no bundle is built in). There is no host
// fallback: no distribution ships vmchamp-gpuview.
func gpuViewFrom(getenv func(string) string, embedded func() (viewerTool, bool)) viewerTool {
	if p := getenv("VMCHAMP_GPUVIEW"); p != "" {
		t := viewerTool{path: p, source: SourceEnv}
		if !project.IsFile(p) {
			t.err = fmt.Errorf("VMCHAMP_GPUVIEW=%s: no such file", p)
		}
		return t
	}
	if t, ok := embedded(); ok {
		return t
	}
	return viewerTool{err: errNoGPUView}
}

// gpuViewIn is the bundle's vmchamp-gpuview in dir (extracted); a bundle
// from before it has none.
func gpuViewIn(dir string) viewerTool {
	p := filepath.Join(dir, gpuViewBin)
	if !project.IsFile(p) {
		return viewerTool{source: SourceEmbedded, err: errors.New("no GPU viewer: the built-in viewer bundle has no " + gpuViewBin + " · set VMCHAMP_GPUVIEW")}
	}
	return viewerTool{path: p, source: SourceEmbedded, version: unknownVersion}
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
