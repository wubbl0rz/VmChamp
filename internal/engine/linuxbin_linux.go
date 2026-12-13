package engine

// linuxExe is the Linux vmchamp that runs in a machine (its boot step, tap
// client, guest tools) and as the builder's init: this binary.
func linuxExe() (string, error) { return helperExe() }
