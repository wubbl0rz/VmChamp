package engine

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// gpuViewBin is vmchamp's own viewer (tools/gpuview). On macOS it comes in
// the vm bundle, beside vmchamp-krun (tools/vmassets-darwin/build.sh), and
// shows the screens of vm machines (DisplaySocket).
const gpuViewBin = "vmchamp-gpuview"

// GPUViewTool is the vmchamp-gpuview to run: $VMCHAMP_GPUVIEW, else the
// one of the vm bundle (macOS).
func GPUViewTool() (string, error) {
	if p := os.Getenv("VMCHAMP_GPUVIEW"); p != "" {
		if !filepath.IsAbs(p) || !project.IsFile(p) {
			return "", fmt.Errorf("VMCHAMP_GPUVIEW=%s: not the absolute path of a file", p)
		}
		return p, nil
	}
	return bundledGPUView()
}

// ScreenMachine says whether a machine with backend runs its desktop on a
// screen of its own here (vm machines on macOS, DisplaySocket).
func ScreenMachine(backend string) bool { return vmScreens && backend == BackendVM }
