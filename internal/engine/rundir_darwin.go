package engine

import "os"

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 104

// osUserRunDir: macOS has no /run/user, and $TMPDIR and /tmp are long or
// cleaned after days unused, which a machine running for days must not
// meet. So the user's runtime dir is darwinRunDir, made here if missing.
func osUserRunDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	d := darwinRunDir(home)
	os.MkdirAll(d, 0o700)
	return d
}
