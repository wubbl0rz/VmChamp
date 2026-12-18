//go:build !darwin

package engine

// hostViewer is the vncviewer to run for the host's one at path: that one
// (viewerapp_darwin.go makes an app of it on macOS).
func hostViewer(path string) (string, error) { return path, nil }
