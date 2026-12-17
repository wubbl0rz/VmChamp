//go:build !darwin

package engine

import "fmt"

// bundledGPUView: only macOS's vm bundle has one.
func bundledGPUView() (string, error) {
	return "", fmt.Errorf("no %s on this system (VMCHAMP_GPUVIEW=FILE names one)", gpuViewBin)
}
