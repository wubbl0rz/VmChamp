package settings

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// FormatMem is setup's proposal, so ParseMemory must read it back exactly.
func TestFormatMem(t *testing.T) {
	for mib, want := range map[int]string{8192: "8 GiB", 9728: "9.5 GiB", 1536: "1.5 GiB", 1000: "1000 MiB", 512: "512 MiB"} {
		got := FormatMem(mib)
		if got != want {
			t.Errorf("FormatMem(%d) = %q, want %q", mib, got, want)
		}
		if b, err := runcfg.ParseMemory(got); err != nil || b != int64(mib)<<20 {
			t.Errorf("ParseMemory(%q) = %d, %v", got, b, err)
		}
	}
}
