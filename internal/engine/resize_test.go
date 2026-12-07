package engine

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestBackendResize(t *testing.T) {
	ctx := context.Background()
	if err := (DockerBackend{}).Resize(ctx, io.Discard, "c", Sizes{CPUs: 2}, nil); err == nil || err.Error() != "a container has no sizes" {
		t.Errorf("docker: %v", err)
	}
}

func TestResizable(t *testing.T) {
	for _, tc := range []struct {
		backend, keys string
	}{
		{BackendVM, "cpus memory disk nested network"},
		{BackendContainer, "network"},
	} {
		var got []string
		for _, k := range []string{"cpus", "memory", "disk", "nested", "network", "clone", "persist"} {
			if Resizable(tc.backend, k) {
				got = append(got, k)
			}
		}
		if strings.Join(got, " ") != tc.keys {
			t.Errorf("%s: %q, want %q", tc.backend, got, tc.keys)
		}
	}
}

func TestNetworks(t *testing.T) {
	for _, tc := range []struct {
		backend string
		vsock   bool
		want    string
	}{
		{BackendContainer, false, "all internet filtered closed"},
		{BackendContainer, true, "all internet filtered closed"},
		{BackendVM, true, "all internet filtered closed"},
		{BackendVM, false, "all internet filtered"},
	} {
		if got := strings.Join(CapsOf(tc.backend).Networks(tc.vsock), " "); got != tc.want {
			t.Errorf("%s vsock %v: %s, want %s", tc.backend, tc.vsock, got, tc.want)
		}
	}
	if DefaultNetwork(BackendVM) != NetInternet || DefaultNetwork(BackendContainer) != NetInternet {
		t.Error("DefaultNetwork")
	}
}
