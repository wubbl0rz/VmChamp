//go:build !linux && !darwin

package engine

import "errors"

// GPUViewTool: GPU machines and their viewer are Linux-only, screens of vm
// machines macOS-only.
func GPUViewTool() (path, source string, err error) {
	return "", "", errors.New("the GPU viewer needs a Linux or macOS host")
}
