package guest

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeClock makes the machine's clock t (moving on as set) for the test;
// set gets what SetTime set it to.
func fakeClock(t *testing.T, at time.Time, fail error) (set *[]time.Time) {
	t.Helper()
	oldNow, oldSet, oldAge := now, setClock, age
	t.Cleanup(func() { now, setClock, age = oldNow, oldSet, oldAge })
	age = func() time.Duration { return 0 }
	set = new([]time.Time)
	now = func() time.Time { return at }
	setClock = func(t time.Time) error {
		if fail != nil {
			return fail
		}
		*set = append(*set, t)
		return nil
	}
	return set
}

func TestSetTime(t *testing.T) {
	host := time.Date(2026, 12, 2, 13, 44, 29, 0, time.UTC)
	nanos := strconv.FormatInt(host.UnixNano(), 10)
	for _, c := range []struct {
		name string
		off  time.Duration // the machine's clock minus the host's
		set  bool
	}{
		{"right", 0, false},
		{"within the slack, behind", -ClockSlack, false},
		{"within the slack, ahead", 1500 * time.Millisecond, false},
		{"paused 3 minutes", -180*time.Second - 600*time.Millisecond, true},
		{"just past the slack", -ClockSlack - time.Millisecond, true},
		{"ahead (the host's clock went back)", 10 * time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			set := fakeClock(t, host.Add(c.off), nil)
			var out bytes.Buffer
			if err := SetTime(&out, nanos); err != nil {
				t.Fatal(err)
			}
			off, didSet, err := ParseSetTime(out.String())
			if err != nil || off != c.off || didSet != c.set {
				t.Errorf("output %q: %v %v %v, want %v %v", out.String(), off, didSet, err, c.off, c.set)
			}
			switch {
			case !c.set && len(*set) != 0:
				t.Errorf("set the clock to %v", *set)
			case c.set && (len(*set) != 1 || !(*set)[0].Equal(host)):
				t.Errorf("set the clock to %v, want %v", *set, host)
			}
		})
	}
}

// The time the process took to start counts as the host's clock going
// on: the machine's is that much less behind.
func TestSetTimeStart(t *testing.T) {
	host := time.Date(2026, 12, 2, 13, 44, 29, 0, time.UTC)
	set := fakeClock(t, host.Add(-time.Minute), nil)
	age = func() time.Duration { return 700 * time.Millisecond }
	var out bytes.Buffer
	if err := SetTime(&out, strconv.FormatInt(host.UnixNano(), 10)); err != nil {
		t.Fatal(err)
	}
	if want := FormatSetTime(-time.Minute-700*time.Millisecond, true); out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
	if len(*set) != 1 || !(*set)[0].Equal(host.Add(700*time.Millisecond)) {
		t.Errorf("set %v", *set)
	}
	// One that cannot be: at most ClockSlack.
	age = func() time.Duration { return time.Hour }
	out.Reset()
	SetTime(&out, strconv.FormatInt(host.UnixNano(), 10))
	if want := FormatSetTime(-time.Minute-ClockSlack, true); out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
	if a := procAge(); a < 0 || a > time.Hour {
		t.Errorf("procAge %v", a)
	}
}

func TestSetTimeRefuses(t *testing.T) {
	set := fakeClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	for _, arg := range []string{"", "x", "-5", "0", "12.5", "1700000000000000000", "99999999999999999999"} {
		var out bytes.Buffer
		if err := SetTime(&out, arg); err == nil || out.Len() != 0 {
			t.Errorf("%q: %v, %q", arg, err, out.String())
		}
	}
	if len(*set) != 0 {
		t.Errorf("set the clock: %v", *set)
	}
}

func TestSetTimeFails(t *testing.T) {
	host := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	fakeClock(t, host.Add(-time.Minute), errors.New("operation not permitted"))
	var out bytes.Buffer
	err := SetTime(&out, strconv.FormatInt(host.UnixNano(), 10))
	if err == nil || !strings.Contains(err.Error(), "operation not permitted") || out.Len() != 0 {
		t.Errorf("%v, %q", err, out.String())
	}
}

func TestParseSetTime(t *testing.T) {
	for _, s := range []string{"", "set", "set x", "kept 1 2", "moved 5", "set 5x", "set 5\nWelcome!"} {
		if _, _, err := ParseSetTime(s); err == nil {
			t.Errorf("%q: no error", s)
		}
	}
	if off, set, err := ParseSetTime(FormatSetTime(-3*time.Second, true)); off != -3*time.Second || !set || err != nil {
		t.Errorf("round trip: %v %v %v", off, set, err)
	}
	if off, set, err := ParseSetTime("Welcome!\nkept 12\n"); off != 12 || set || err != nil {
		t.Errorf("after noise: %v %v %v", off, set, err)
	}
}
