package main

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// The warning: only with the feature docker, only for the host's
// networks in 10.123.0.0/16 (or around it).
func TestDockerNetOverlap(t *testing.T) {
	p := netip.MustParsePrefix
	lan := []netip.Prefix{p("172.17.0.0/16"), p("10.123.7.0/24"), p("192.168.1.0/24"), p("10.0.0.0/8")}
	if got := dockerNetOverlap([]string{"build", "mise"}, lan); got != nil {
		t.Errorf("without docker: %v", got)
	}
	got := dockerNetOverlap([]string{"build", "docker"}, lan)
	if !slices.Equal(got, []netip.Prefix{p("10.123.7.0/24"), p("10.0.0.0/8")}) {
		t.Errorf("overlap %v", got)
	}
	if d := dockerNetDetail(got); !strings.Contains(d, "(10.123.0.0/16) overlap the host's 10.123.7.0/24, 10.0.0.0/8") {
		t.Errorf("detail %q", d)
	}
	if got := dockerNetOverlap([]string{"docker"}, lan[:1]); got != nil {
		t.Errorf("172.17: %v", got)
	}
}
