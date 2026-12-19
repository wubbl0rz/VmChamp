package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On macOS the viewer of VNC desktops is the vm bundle's vmchamp-gpuview,
// beside vmchamp-krun, and ours (--vnc): no host vncviewer before it.
func TestViewerDarwinBesideKrun(t *testing.T) {
	t.Setenv("VMCHAMP_VNCVIEWER", "")
	t.Setenv("VMCHAMP_GPUVIEW", "")
	dir := t.TempDir()
	krun := filepath.Join(dir, krunBin)
	os.WriteFile(krun, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("VMCHAMP_KRUN", krun)

	if _, _, _, err := ViewerTool(); err == nil || !strings.Contains(err.Error(), "has no "+gpuViewBin+" beside it") {
		t.Errorf("no viewer beside krun: %v", err)
	}
	os.WriteFile(filepath.Join(dir, gpuViewBin), []byte("#!/bin/sh\n"), 0o755)
	path, source, own, err := ViewerTool()
	if err != nil || path != filepath.Join(dir, gpuViewBin) || source != SourceEmbedded || !own {
		t.Errorf("ViewerTool: %s %s own %v %v", path, source, own, err)
	}
	if p, src, _, err := LookViewerTool(); err != nil || p != path || src != SourceEmbedded {
		t.Errorf("LookViewerTool: %s %s %v", p, src, err)
	}
}
