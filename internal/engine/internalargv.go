package engine

// internalSub is the internal command of the argv of a vmchamp process
// (argv[0] the binary: `vmchamp internal NAME …`, how vmchamp starts its
// own helpers) and its arguments; "" for another argv.
func internalSub(argv []string) (string, []string) {
	if len(argv) < 3 || argv[1] != "internal" {
		return "", nil
	}
	return argv[2], argv[3:]
}
