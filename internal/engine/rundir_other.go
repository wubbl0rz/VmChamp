//go:build !linux && !darwin

package engine

// sunPathMax: the smallest sun_path size of the BSDs, the NUL included.
const sunPathMax = 104

// osUserRunDir: none; runtime dirs go to $TMPDIR (vmRuntimePath).
func osUserRunDir() string { return "" }
