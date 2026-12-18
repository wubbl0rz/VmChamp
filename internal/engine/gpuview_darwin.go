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
