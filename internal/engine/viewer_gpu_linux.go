package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// GPUViewTool is the vmchamp-gpuview to run for a GPU machine's screen:
// $VMCHAMP_GPUVIEW (source env), else the embedded viewer bundle's,
// extracted once to the cache with vncviewer (the same lock), else an
// error naming VMCHAMP_GPUVIEW.
func GPUViewTool() (path, source string, err error) {
	t := gpuViewFrom(os.Getenv, embeddedGPUView)
	return t.path, t.source, t.err
}

func embeddedGPUView() (viewerTool, bool) {
	t, ok := embeddedViewer()
	if !ok {
		return t, false
	}
	if t.err != nil {
		if u := errors.Unwrap(t.err); u != nil {
			t.err = u // embeddedViewer says "vnc viewer: …"
		}
		return viewerTool{source: SourceEmbedded, err: fmt.Errorf("gpu viewer: %w", t.err)}, true
	}
	return gpuViewIn(filepath.Dir(t.path)), true
}
