package engine

import (
	"strings"

	"golang.org/x/sys/unix"
)

// statTun looks at the tun device at path.
func statTun(path string) tunState {
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return tunState{}
	}
	return tunState{exists: true, rw: unix.Access(path, unix.R_OK|unix.W_OK) == nil}
}

// localEngine tells whether the engine runs on this host (a unix
// socket): only then is its /dev/net/tun the one here.
func localEngine() bool {
	ep, err := hostEndpoint()
	return err == nil && strings.HasPrefix(ep.Host, "unix://")
}
