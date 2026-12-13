package netd

import (
	"net/netip"
	"os"
)

// hostRoutes is the destinations of the host's IPv4 routes
// (/proc/net/route, main table) but the default route.
func hostRoutes() []netip.Prefix {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseRoutes(f)
}
