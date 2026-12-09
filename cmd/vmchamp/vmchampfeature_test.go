package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The vmchamp feature links the guest binary where the host mounts it
// (plan.GuestBin) instead of copying it into the layer.
func TestVmchampFeatureLinksGuestBin(t *testing.T) {
	cat, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	f := cat["vmchamp"]
	if f == nil {
		t.Fatal("no feature vmchamp")
	}
	if got := f.Script["default"]; !strings.HasPrefix(got, "ln -sfn "+plan.GuestBin+" ") {
		t.Errorf("script %q does not link %s", got, plan.GuestBin)
	}
}
