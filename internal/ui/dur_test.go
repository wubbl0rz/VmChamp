package ui

import (
	"testing"
	"time"
)

// Whole minutes and hours read as 2m and 1h: Go's String gives 2m0s and
// 1h0m0s ("ready in 2m0s").
func TestDurWhole(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{850 * time.Millisecond, "850ms"},
		{3400 * time.Millisecond, "3.4s"},
		{59960 * time.Millisecond, "1m"},
		{time.Minute, "1m"},
		{72 * time.Second, "1m12s"},
		{2 * time.Minute, "2m"},
		{10 * time.Minute, "10m"},
		{time.Hour, "1h"},
		{time.Hour + 5*time.Minute, "1h5m"},
		{time.Hour + 5*time.Second, "1h0m5s"},
		{2*time.Hour + 30*time.Minute + 4*time.Second, "2h30m4s"},
	} {
		if got := Dur(c.d); got != c.want {
			t.Errorf("Dur(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
