//go:build !linux && !darwin

package fork

// FreeBytes is the room on dir's filesystem; 0: unknown (only Linux
// and macOS ask for now).
func FreeBytes(dir string) int64 { return 0 }

// SameFS: not known here, so not.
func SameFS(a, b string) bool { return false }

// renameNoReplace renames from to to, an error if to is there: a look
// first (no renameat2 here).
func renameNoReplace(from, to string) error { return renameChecked(from, to) }
