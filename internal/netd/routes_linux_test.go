package netd

import (
	"os"
	"slices"
	"testing"
)

// The routes rtnetlink gives are those /proc/net/route shows.
func TestNetlinkRoutes(t *testing.T) {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		t.Skip(err)
	}
	defer f.Close()
	str := func(rs []Route) (out []string) {
		for _, r := range rs {
			gw := ""
			if r.Gateway.IsValid() && !r.Gateway.IsUnspecified() {
				gw = r.Gateway.String()
			}
			out = append(out, r.Dst.String()+" "+gw)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	want, got := str(parseProcRoutes(f)), str(hostRoutes())
	if !slices.Equal(got, want) {
		t.Errorf("rtnetlink %q\n/proc %q", got, want)
	}
}
