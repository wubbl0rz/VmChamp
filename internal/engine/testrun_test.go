package engine

import (
	"maps"
	"testing"
)

// An image or volume gets the run's label in a test run, and never one
// it inherited from another run's image.
func TestLabelTestRun(t *testing.T) {
	inherited := func() map[string]string { return map[string]string{"a": "b", TestRunLabel: "other"} }
	for _, tc := range []struct {
		run      string
		in, want map[string]string
	}{
		{"", nil, nil},
		{"", inherited(), map[string]string{"a": "b"}},
		{"r1", nil, map[string]string{TestRunLabel: "r1"}},
		{"r1", inherited(), map[string]string{"a": "b", TestRunLabel: "r1"}},
	} {
		t.Setenv(TestRunEnv, tc.run)
		if got := labelTestRun(tc.in); !maps.Equal(got, tc.want) {
			t.Errorf("run %q: %v, want %v", tc.run, got, tc.want)
		}
	}
}
