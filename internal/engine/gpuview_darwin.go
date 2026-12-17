package engine

import (
	"fmt"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// bundledGPUView is the vm bundle's vmchamp-gpuview, beside vmchamp-krun.
func bundledGPUView() (string, error) {
	krun, err := KrunTool()
	if err != nil {
		return "", err
	}
	p := filepath.Join(filepath.Dir(krun), gpuViewBin)
	if !project.IsFile(p) {
		return "", fmt.Errorf("%s has no %s beside it (VMCHAMP_GPUVIEW=FILE names one)", krun, gpuViewBin)
	}
	return p, nil
}
