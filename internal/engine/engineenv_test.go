package engine

import (
	"strings"
	"testing"
)

// $VMCHAMP_ENGINE takes vm only: unset or empty is no value, anything
// else is refused, naming the value and the one it takes.
func TestCheckEngineEnv(t *testing.T) {
	for _, tc := range []struct {
		v      string
		ok, vm bool
	}{
		{"", true, false},
		{"vm", true, true},
		{"VM", false, false},
		{"docker", false, false},
		{"unix:///run/docker.sock", false, false},
		{" vm", false, false},
	} {
		t.Setenv(EngineEnv, tc.v)
		err := CheckEngineEnv()
		if (err == nil) != tc.ok || BuildInVM() != tc.vm {
			t.Errorf("%s=%q: err %v, BuildInVM %t", EngineEnv, tc.v, err, BuildInVM())
		}
		if err != nil && (!strings.Contains(err.Error(), "the only one is vm") || !strings.Contains(err.Error(), `"`+tc.v+`"`)) {
			t.Errorf("%s=%q: %v, want it to name the value and vm", EngineEnv, tc.v, err)
		}
	}
}
