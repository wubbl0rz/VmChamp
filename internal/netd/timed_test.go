package netd

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// timedNet is a Net in filtered (no rules) that switches between
// filtered, internet and all, with its control socket.
func timedNet(t *testing.T) (*Net, string, context.Context) {
	t.Helper()
	f := filter(t, "")
	modes := func(m string) (Policy, bool, error) {
		switch m {
		case "filtered":
			return f, true, nil
		case "internet":
			return egress.Internet(), false, nil
		case "all":
			return egress.All(), true, nil
		}
		return nil, false, fmt.Errorf("no mode %s", m)
	}
	n, _, _ := vm(t, Config{Policy: f, HostAlias: true, Mode: "filtered", Modes: modes})
	ctl := filepath.Join(t.TempDir(), "ctl")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	return n, ctl, ctx
}

// waitMode waits up to d for n's mode to be want.
func waitMode(t *testing.T, n *Net, want string, d time.Duration) {
	t.Helper()
	end := time.Now().Add(d)
	for n.Mode() != want {
		if time.Now().After(end) {
			t.Fatalf("mode %s after %v, want %s", n.Mode(), d, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestTimedSwitchReverts: filtered → internet until a time over the
// control socket; "mode" says it with its end; at the end netd goes back
// to filtered by itself, and its open flows end (into filtered).
func TestTimedSwitchReverts(t *testing.T) {
	t.Parallel()
	n, ctl, ctx := timedNet(t)
	until := time.Now().Truncate(time.Second).Add(2 * time.Second)
	cmd := "mode internet until " + strconv.FormatInt(until.Unix(), 10) + " then filtered"
	if _, err := Control(ctx, ctl, cmd); err != nil {
		t.Fatal(err)
	}
	st, err := QueryMode(ctx, ctl)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != "internet" || !st.Until.Equal(until) || st.After != "filtered" {
		t.Fatalf("mode during the switch: %+v", st)
	}
	closed := make(chan struct{})
	n.track(netip.MustParseAddrPort("203.0.113.9:443"), "tcp", func() { close(closed) })
	waitMode(t, n, "filtered", 5*time.Second)
	if time.Now().Before(until) {
		t.Errorf("back to filtered before the end (%s)", until)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the open flow did not end at the switch back to filtered")
	}
	if st, err := QueryMode(ctx, ctl); err != nil || st.Timed() || st.Mode != "filtered" {
		t.Errorf("mode after the end: %+v %v", st, err)
	}
}

// TestTimedSwitchCancelled: another switch ends a timed one (it does
// not come back later); a new timed switch replaces one; a switch to
// the mode after ends it early.
func TestTimedSwitchCancelled(t *testing.T) {
	t.Parallel()
	n, ctl, ctx := timedNet(t)
	if err := n.SwitchModeUntil("internet", time.Now().Add(100*time.Millisecond), "filtered"); err != nil {
		t.Fatal(err)
	}
	if _, err := Control(ctx, ctl, "mode all"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if st := n.State(); st.Mode != "all" || st.Timed() {
		t.Errorf("after a switch to all and the old end: %+v", st)
	}

	if err := n.SwitchModeUntil("internet", time.Now().Add(100*time.Millisecond), "all"); err != nil {
		t.Fatal(err)
	}
	if err := n.SwitchModeUntil("internet", time.Now().Add(time.Hour), "filtered"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if st := n.State(); st.Mode != "internet" || st.After != "filtered" {
		t.Errorf("a timed switch replaced by another: %+v", st)
	}
	if _, err := Control(ctx, ctl, "mode filtered"); err != nil {
		t.Fatal(err)
	}
	if st := n.State(); st.Mode != "filtered" || st.Timed() {
		t.Errorf("ended early: %+v", st)
	}
}

// TestTimedSwitchRefused: an end in the past, the same mode after, a
// mode without policy (closed) and a malformed command are refused, the
// mode stays.
func TestTimedSwitchRefused(t *testing.T) {
	t.Parallel()
	n, ctl, ctx := timedNet(t)
	future := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	for _, cmd := range []string{
		"mode internet until 1000 then filtered",
		"mode internet until " + future + " then internet",
		"mode closed until " + future + " then filtered",
		"mode internet until " + future + " then closed",
		"mode internet until soon then filtered",
		"mode internet for 10m",
	} {
		if _, err := Control(ctx, ctl, cmd); err == nil {
			t.Errorf("%s: no error", cmd)
		}
		if st := n.State(); st.Mode != "filtered" || st.Timed() {
			t.Errorf("%s: mode %+v", cmd, st)
		}
	}
}

func TestModeStateString(t *testing.T) {
	t.Parallel()
	for _, s := range []ModeState{{Mode: "filtered"}, {Mode: "internet", Until: time.Unix(1764855120, 0), After: "filtered"}} {
		got, err := ParseModeState(s.String())
		if err != nil || got.Mode != s.Mode || !got.Until.Equal(s.Until) || got.After != s.After {
			t.Errorf("%q: %+v %v", s.String(), got, err)
		}
	}
	if got := (ModeState{Mode: "all", Until: time.Unix(5, 0), After: "internet"}).String(); got != "all until 5 then internet" {
		t.Errorf("String: %q", got)
	}
	for _, bad := range []string{"", "a b", "internet until x then filtered", "internet till 5 then filtered", "internet until -1 then filtered"} {
		if _, err := ParseModeState(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestTimedRuleExpires: a timed rule (vmchamp filter add --for, the
// file egress.WatchTimed reads) lets the guest through before the file's
// deny until its end by the clock (a fake one here), then netd refuses
// again by itself: no command, no switch.
func TestTimedRuleExpires(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	rs, errs := egress.Parse([]byte("deny ip/tcp 198.20.0.0/24:443\n"), []egress.GroupSource{egress.Shipped(nil, "")})
	if errs != nil {
		t.Fatal(errs)
	}
	path := filepath.Join(t.TempDir(), "p.timed")
	now := time.Now()
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	tf := egress.WatchTimed(path, nil)
	tf.SetClock(clock)
	f := egress.NewFilter(func() *egress.Rules { return tf.Apply(rs) }, nil)
	ts := []egress.TimedRule{{Until: now.Add(time.Minute).Truncate(time.Second), Text: "allow ip/tcp 198.20.0.5/32:443"}}
	if err := os.WriteFile(path, egress.FormatTimed(ts), 0o600); err != nil {
		t.Fatal(err)
	}
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: f, Mode: "filtered", Dial: dial})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ap := netip.MustParseAddrPort("198.20.0.5:443")
	gc, err := dialGuest(ctx, s, ap)
	if err != nil {
		t.Fatalf("with the timed rule: %v", err)
	}
	roundTrip(t, gc)
	gc.Close()
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	if _, err := dialGuest(ctx, s, ap); err == nil {
		t.Fatal("reached it after the timed rule's end")
	}
	l.waitLog(t, "deny tcp "+ap.String())
}
