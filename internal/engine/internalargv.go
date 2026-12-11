package engine

// internalSub returns NAME and its args for a `vmchamp internal NAME …`
// argv (how vmchamp starts its helpers), "" for any other.
func internalSub(argv []string) (string, []string) {
	if len(argv) < 3 || argv[1] != "internal" {
		return "", nil
	}
	return argv[2], argv[3:]
}
