//go:build !linux

package engine

import "errors"

func landlockAvailable() bool { return false }

var errGPULinux = errors.New("gpu native: only on Linux hosts (DRM native context of an AMD GPU)")

// CheckGPU: no GPU machines here.
func CheckGPU(mode string) (string, error) {
	if mode == "" {
		return "", nil
	}
	return "", errGPULinux
}

func gpuNode() (struct{ Path string }, error) { return struct{ Path string }{}, errGPULinux }

// NoGPUReason: no GPU machines here.
func NoGPUReason() string { return "only on Linux hosts" }
