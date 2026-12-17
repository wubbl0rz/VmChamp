//go:build !linux

package engine

import "errors"

var errGPULinux = errors.New("gpu native: only on Linux hosts (DRM native context of an AMD GPU)")

// CheckGPU: no GPU machines here.
func CheckGPU(mode string) error {
	if mode == "" {
		return nil
	}
	return errGPULinux
}

func gpuNode() (struct{ Path string }, error) { return struct{ Path string }{}, errGPULinux }
