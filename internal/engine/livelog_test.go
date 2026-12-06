//go:build builderlive || qbuilderlive

package engine

import (
	"strings"
	"testing"
)

// testLog writes a live test's progress output to its log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
