package settings

import (
	"slices"
	"strings"
	"testing"
)

// The completion's memory: the steps below the cap, the cap last; each
// as setup memory= takes it, within the host's. disk: 50 to 250 GiB in
// 50 GiB steps.
func TestKeyValuesSizes(t *testing.T) {
	small := Host{CPUs: 4, MemMiB: 14 * 1024}
	if got, want := KeyValues(small, "memory"), []string{"2G", "4G", "6G", "8G", "12G"}; !slices.Equal(got, want) {
		t.Errorf("14 GiB host: %q, want %q", got, want)
	}
	odd := Host{CPUs: 4, MemMiB: 14988} // cap 12 GiB
	if got := KeyValues(odd, "memory"); got[len(got)-1] != "12G" || slices.Contains(got, "16G") {
		t.Errorf("14988 MiB host: %q", got)
	}
	big := Host{CPUs: 64, MemMiB: 256 * 1024}
	want := []string{"2G", "4G", "6G", "8G", "12G", "16G", "24G", "32G", "48G", "64G", "96G", "128G", "192G", "254G"}
	if got := KeyValues(big, "memory"); !slices.Equal(got, want) {
		t.Errorf("256 GiB host: %q, want %q", got, want)
	}
	if got := KeyValues(Host{CPUs: 2, MemMiB: 2500}, "memory"); !slices.Equal(got, []string{"256M"}) {
		t.Errorf("tiny host: %q", got)
	}
	if got := KeyValues(Host{}, "memory"); got[len(got)-1] != "64G" {
		t.Errorf("unknown memory: %q", got)
	}
	for _, h := range []Host{small, odd, big} {
		for _, v := range KeyValues(h, "memory") {
			if _, err := memParser(h)(v); err != nil {
				t.Errorf("memory=%s: %v", v, err)
			}
		}
	}
	ds := KeyValues(small, "disk")
	if !slices.Equal(ds, []string{"50G", "100G", "150G", "200G", "250G"}) {
		t.Errorf("disk: %q", ds)
	}
	for _, v := range ds {
		if _, err := parseDisk(v); err != nil {
			t.Errorf("disk=%s: %v", v, err)
		}
	}
}

// The current value: the sizes as setup takes them, none where the
// backend has none or without settings.
func TestCurrentValue(t *testing.T) {
	s := &Settings{Backend: "vm", CPUs: 3, MemMiB: 9728, DiskGiB: 120}
	for k, want := range map[string]string{"cpus": "3", "memory": "9728M", "disk": "120G", "network": ""} {
		if got := CurrentValue(s, k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	if got := CurrentValue(&Settings{Backend: "vm", MemMiB: 8192}, "memory"); got != "8G" {
		t.Errorf("8 GiB: %q", got)
	}
	if got := CurrentValue(&Settings{Backend: "container", CPUs: 3}, "cpus"); got != "" {
		t.Errorf("container: %q", got)
	}
	if got := CurrentValue(nil, "cpus"); got != "" {
		t.Errorf("nil: %q", got)
	}
}

// cpus= completes the steps up to the host's CPUs, then the most.
func TestCPUsValues(t *testing.T) {
	for _, c := range []struct {
		cpus int
		want string
	}{
		{15, "1 2 4 6 8 12 15"},
		{16, "1 2 4 6 8 12 16"},
		{4, "1 2 4"},
		{1, "1"},
		{0, "1 2 4 6 8 12 16"},
	} {
		if got := strings.Join(cpusValues(Host{CPUs: c.cpus}), " "); got != c.want {
			t.Errorf("%d CPUs: %s, want %s", c.cpus, got, c.want)
		}
	}
}
