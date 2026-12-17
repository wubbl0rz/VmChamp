// TEST ONLY: remove before merge to master.

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

func TestCheckTestUDPFwd(t *testing.T) {
	var out bytes.Buffer
	vm := &settings.Settings{Backend: "vm", Network: "internet"}
	if err := checkTestUDPFwd(&out, vm); err != nil || out.Len() != 0 {
		t.Fatalf("unset: %v, %q", err, out.String())
	}
	t.Setenv("VMCHAMP_TEST_UDPFWD", "47998-48000,48002,48010")
	if err := checkTestUDPFwd(&out, vm); err != nil || !strings.Contains(out.String(), "47998,47999,48000,48002,48010") {
		t.Fatalf("set: %v, %q", err, out.String())
	}
	for _, s := range []*settings.Settings{{Backend: "container", Network: "internet"}, {Backend: "vm", Network: "closed"}} {
		if err := checkTestUDPFwd(&out, s); err == nil || !strings.Contains(err.Error(), "VMCHAMP_TEST_UDPFWD") {
			t.Errorf("%s %s: %v", s.Backend, s.Network, err)
		}
	}
	t.Setenv("VMCHAMP_TEST_UDPFWD", "80")
	if err := checkTestUDPFwd(&out, vm); err == nil || !strings.Contains(err.Error(), "VMCHAMP_TEST_UDPFWD") {
		t.Errorf("port 80: %v", err)
	}
}
