package netd

import "os"

func hostRoutes() []Route {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseProcRoutes(f)
}
