package netd

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
)

// What filtered refuses is recorded with the line that would allow it,
// and served on the control socket: the record, live, cleared.
func TestBlockedRecord(t *testing.T) {
	t.Parallel()
	echo := echoTCP(t)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, echo.Addr().(*net.TCPAddr).AddrPort())
	}
	rec := blocks.Open("", nil)
	n, c, l := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\nallow ip/tcp ok.test:@ssh\ndeny name/https other.test:@https\n"), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}, Blocks: rec})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctl := filepath.Join(t.TempDir(), "netd.sock")
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	st, live, err := FollowBlocked(ctx, ctl)
	if err != nil || len(st.Targets) != 0 {
		t.Fatalf("follow: %+v %v", st, err)
	}
	s := guest(t, c)

	// vmchamp's own tries (start's LAN check) stay out.
	if err := IgnoreBlocked(ctx, ctl, time.Minute, []netip.AddrPort{netip.AddrPortFrom(okIP, 23)}); err != nil {
		t.Fatal(err)
	}
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 23)); err == nil {
		t.Error("reached :23")
	}
	ask(t, s, false, "evil.test.", dns.TypeA, 0)
	ask(t, s, false, "evil.test.", dns.TypeAAAA, 0) // the same, within a second
	ask(t, s, false, "ads.test.", dns.TypeA, 0)
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 25)); err == nil {
		t.Error("reached :25")
	}
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 443))
	if err != nil {
		t.Fatal(err)
	}
	gc.Write(helloFor(t, "other.test"))
	l.waitLog(t, "TLS server name other.test")
	gc.Close()

	want := map[string]blocks.Event{
		"allow name/https evil.test:@https":  {Kind: "dns", Name: "evil.test"},
		"allow name/https ads.test:@https":   {Kind: "dns", Name: "ads.test"},
		"allow ip/tcp ok.test:25":            {Kind: "tcp", Name: "ok.test", Addr: okIP.String(), Port: 25},
		"allow name/https other.test:@https": {Kind: "tcp", Name: "other.test", Addr: okIP.String(), Port: 443, Carries: "https", Rule: 3, RuleText: "deny name/https other.test:@https"},
	}
	got := map[string]blocks.Event{}
	for len(got) < len(want) {
		select {
		case m := <-live:
			if m.Event == nil {
				t.Fatalf("message %+v", m)
			}
			e := *m.Event
			if _, dup := got[e.Suggest()]; dup {
				t.Errorf("twice: %+v", e)
			}
			got[e.Suggest()] = e
		case <-ctx.Done():
			t.Fatalf("live: got %+v", got)
		}
	}
	for k, w := range want {
		e := got[k]
		e.Time = time.Time{}
		if e != w {
			t.Errorf("%s: %+v, want %+v", k, e, w)
		}
	}

	s2, err := Blocked(ctx, ctl)
	if err != nil || len(s2.Targets) != 4 || len(s2.Events) != 4 {
		t.Fatalf("blocked: %+v %v", s2, err)
	}
	for _, tg := range s2.Targets {
		if tg.Allow == "allow name/https other.test:@https" && tg.Rule != 3 {
			t.Errorf("other.test without its rule: %+v", tg)
		}
	}
	if err := ClearBlocked(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-live:
		if !m.Clear {
			t.Errorf("after clear: %+v", m)
		}
	case <-ctx.Done():
		t.Fatal("no clear")
	}
	if s3, err := Blocked(ctx, ctl); err != nil || len(s3.Targets) != 0 {
		t.Errorf("after clear: %+v %v", s3, err)
	}
}

// Without a record (a mode but filtered) blocked is an error.
func TestBlockedNone(t *testing.T) {
	t.Parallel()
	n, _, _ := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\n")})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctl := filepath.Join(t.TempDir(), "netd.sock")
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	if _, err := Blocked(ctx, ctl); err == nil {
		t.Error("blocked without a record")
	}
	if _, _, err := FollowBlocked(ctx, ctl); err == nil {
		t.Error("follow without a record")
	}
	// The forwards' commands go on as before.
	if _, err := Control(ctx, ctl, "list"); err != nil {
		t.Error(err)
	}
}
