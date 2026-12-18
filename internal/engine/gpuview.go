package engine

// ScreenMachine says whether a machine with backend runs its desktop on a
// screen of its own here (vm machines on macOS, DisplaySocket), shown by
// vmchamp-gpuview (GPUViewTool). GPU machines on Linux (setting gpu) have
// their own path (GPUAttach).
func ScreenMachine(backend string) bool { return vmScreens && backend == BackendVM }
