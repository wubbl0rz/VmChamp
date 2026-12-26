package engine

// The caged half of netd. `vmchamp internal netd` (the keeper) holds what
// reaches the host: the engine client, the logs, the record of blocks, the
// port claims. It parses no guest traffic. It starts `vmchamp internal
// netd-caged`, confined by NetdConfine, which does all of that.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// NetdConfine confines the caged netd: it reads files (its copies of the
// rules, if any), the registry of forward ports and what name lookups and
// log times need, writes none, and makes internet sockets only. Dirs, not
// files: Landlock's rules stick to the inode, and these files are replaced
// by a rename (a new resolv.conf would be out of reach).
func NetdConfine(files string) ConfineProfile {
	home, _ := os.UserHomeDir()
	ro := append([]string{files}, PortsDirs()...)
	ro = append(ro, "/etc", "/usr/share/zoneinfo",
		"/run/systemd/resolve", "/run/NetworkManager", "/run/resolvconf", "/run/connman")
	for _, f := range []string{"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/localtime"} {
		if real, err := filepath.EvalSymlinks(f); err == nil {
			ro = append(ro, readFrom(real, home))
		}
	}
	p := ConfineProfile{Inet: true}
	for _, d := range ro {
		if _, err := os.Stat(d); d != "" && err == nil && !slices.Contains(p.RO, d) {
			p.RO = append(p.RO, d)
		}
	}
	return p
}

// readFrom is what the caged netd may read for the file real: its dir, or
// the file alone if the dir holds more than such files (/run has the user's
// sockets and runtime dir, the home everything).
func readFrom(real, home string) string {
	dir := filepath.Dir(real)
	if slices.Contains([]string{"/", "/run", "/var", "/var/run", "/tmp", "/var/tmp", "/mnt", "/home", "/usr", "/opt"}, dir) {
		return real
	}
	if home != "" && (dir == home || strings.HasPrefix(dir, home+"/") || strings.HasPrefix(home, dir+"/")) {
		return real
	}
	return dir
}
