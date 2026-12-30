package engine

// ScreenMachine says whether a machine with backend runs its desktop on a
// screen of its own here (vm machines on macOS), shown by vmchamp-gpuview.
// GPU machines on Linux have their own path (GPUAttach).
func ScreenMachine(backend string) bool { return vmScreens && backend == BackendVM }
