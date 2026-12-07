package netd

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// The control command names: what filtered's DNS handed out, by name;
// an error in another mode.
func TestControlNames(t *testing.T) {
	t.Parallel()
	f := filter(t, "allow name/https ok.test:@https\nallow name/https many.test:@https\n")
	modes := func(m string) (Policy, bool, error) {
		if m == "internet" {
			return egress.Internet(), false, nil
		}
		return f, true, nil
	}
	n, c, _ := vm(t, Config{Policy: f, Mode: "filtered", Modes: modes, upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctl := filepath.Join(t.TempDir(), "ctl")
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	if as, more, err := QueryNames(ctx, ctl); err != nil || len(as) != 0 || more != 0 {
		t.Fatalf("before any question: %v %d %v", as, more, err)
	}
	before := time.Now()
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	ask(t, s, true, "many.test.", dns.TypeA, 0)
	ask(t, s, false, "nope.test.", dns.TypeA, 0)
	as, more, err := QueryNames(ctx, ctl)
	if err != nil || more != 0 {
		t.Fatal(more, err)
	}
	by := map[string]int{}
	for _, a := range as {
		by[a.Name]++
		if a.Answered.Before(before.Add(-time.Second)) || !a.Until.Equal(a.Answered.Add(egress.HoldFor)) {
			t.Errorf("times of %v", a)
		}
		if a.Name == "ok.test" && a.Addr != okIP {
			t.Errorf("ok.test: %v", a.Addr)
		}
	}
	// many.test: capped per name (egress's maxPerName); no IPv6, no nope.test.
	if by["ok.test"] != 1 || by["many.test"] != 32 || len(by) != 2 {
		t.Errorf("names: %v", by)
	}
	if _, err := Control(ctx, ctl, "mode internet"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := QueryNames(ctx, ctl); err == nil || !strings.Contains(err.Error(), "not in network mode filtered") {
		t.Errorf("in internet: %v", err)
	}
}

func TestNameLine(t *testing.T) {
	t.Parallel()
	h := egress.HeldAddr{Name: "a.test", Addr: okIP, Answered: time.Unix(5, 7), Until: time.Unix(905, 7)}
	if got, want := nameLine(h), "a.test 93.184.0.7 5000000007 905000000007"; got != want {
		t.Errorf("nameLine = %q, want %q", got, want)
	}
}
