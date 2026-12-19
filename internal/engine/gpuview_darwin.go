package engine

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// GPUViewTool is the vmchamp-gpuview to run for a vm machine's screen on
// macOS (DisplaySocket): $VMCHAMP_GPUVIEW (source env), else the one of
// the vm bundle, beside vmchamp-krun (tools/vmassets-darwin/build.sh).
func GPUViewTool() (path, source string, err error) {
	t := gpuViewFrom(os.Getenv, bundledGPUView)
	return t.path, t.source, t.err
}

// The viewer of VNC desktops (ViewerTool) is the vm bundle's
// vmchamp-gpuview too: macOS has no viewer bundle of its own.
func init() {
	ownViewer = func() (viewerTool, bool) {
		krun, err := KrunTool()
		t := vncViewerBeside(krun, err)
		if t.err == nil && !project.IsFile(t.path) {
			t.err = fmt.Errorf("%s has no %s beside it (VMCHAMP_VNCVIEWER=FILE names another viewer)", krun, gpuViewBin)
		}
		return t, true
	}
	lookOwnViewer = func() (viewerTool, bool) {
		krun, _, _, err := LookKrunTool()
		return vncViewerBeside(krun, err), true
	}
}

// vncViewerBeside is the vmchamp-gpuview beside the vmchamp-krun at krun
// (KrunTool's answer) as the viewer of VNC desktops, with the bundle's
// SDL version.
func vncViewerBeside(krun string, err error) viewerTool {
	if err != nil {
		return viewerTool{source: SourceEmbedded, err: err}
	}
	return viewerIn(filepath.Dir(krun), vmAssets)
}

// bundledGPUView is the vm bundle's vmchamp-gpuview, beside vmchamp-krun.
func bundledGPUView() (viewerTool, bool) {
	krun, err := KrunTool()
	if err != nil {
		return viewerTool{source: SourceEmbedded, err: err}, true
	}
	p := filepath.Join(filepath.Dir(krun), gpuViewBin)
	if !project.IsFile(p) {
		return viewerTool{source: SourceEmbedded, err: fmt.Errorf("%s has no %s beside it (VMCHAMP_GPUVIEW=FILE names one)", krun, gpuViewBin)}, true
	}
	return viewerTool{path: p, source: SourceEmbedded, version: unknownVersion}, true
}
