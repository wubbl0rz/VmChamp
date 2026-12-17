//go:build !linux

package engine

import "errors"

// GPUViewTool: GPU machines and their viewer are Linux-only.
func GPUViewTool() (path, source string, err error) {
	return "", "", errors.New("the GPU viewer needs a Linux host")
}
