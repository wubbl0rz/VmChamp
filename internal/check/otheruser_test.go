package check

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// Another host user's machine on a shared engine (its project not ours
// to read) is no "project directory gone" of ours.
func TestMachineOfOtherUser(t *testing.T) {
	m := &engine.Machine{Name: "vmchamp-pd", State: "stopped", Labels: map[string]string{engine.ProjectLabel: "/home/u1/pd"}}
	pr := probes{dirExists: func(string) bool { return false }}
	if _, ok := machineProblem(m, pr); !ok {
		t.Fatal("a gone directory is a problem")
	}
	pr.notOurs = func(d string) bool { return d == "/home/u1/pd" }
	if it, ok := machineProblem(m, pr); ok {
		t.Errorf("another user's machine: %+v", it)
	}
}
