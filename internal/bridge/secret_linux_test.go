package bridge

import (
	"context"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// askServer is a notification server with buttons: it records the
// questions and the ids closed.
type askServer struct {
	mu      sync.Mutex
	caps    []string
	notes   []askNote
	closed  []uint32
	ids     uint32
	notifed chan uint32
}

type askNote struct {
	app, icon, title, body string
	actions                []string
	urgency                byte
	timeout                int32
}

func (s *askServer) GetCapabilities() ([]string, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps, nil
}

func (s *askServer) setCaps(caps ...string) {
	s.mu.Lock()
	s.caps = caps
	s.mu.Unlock()
}

func (s *askServer) Notify(app string, replaces uint32, icon, title, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _ := hints["urgency"].Value().(byte)
	s.notes = append(s.notes, askNote{app, icon, title, body, actions, u, timeout})
	s.ids++
	s.notifed <- s.ids
	return s.ids, nil
}

func (s *askServer) CloseNotification(id uint32) *dbus.Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = append(s.closed, id)
	return nil
}

// serveAsk serves askServer on the bus at addr.
func serveAsk(t *testing.T, addr string, caps []string) (*askServer, *dbus.Conn) {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	s := &askServer{caps: caps, notifed: make(chan uint32, 8)}
	if err := c.Export(s, notifPath, notifName); err != nil {
		t.Fatal(err)
	}
	if r, err := c.RequestName(notifName, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("name: %v %v", r, err)
	}
	return s, c
}

// The question on a real bus: four buttons, critical, no timeout, its
// own id; a forged ActionInvoked from another connection is ignored,
// the server's counts and takes the notice back; a close is a no; ctx's
// end takes it back without an answer; no "actions": not shown.
func TestDesktopAsk(t *testing.T) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("no dbus-daemon")
	}
	addr := privateBus(t)
	srv, sc := serveAsk(t, addr, []string{"body", "actions"})
	d := testDesktop(t, nil, map[string]string{"DBUS_SESSION_BUS_ADDRESS": addr})
	q := Question{Machine: "app", Name: "gh", Path: "/h/tok", Comment: "<b>"}
	next := func() uint32 {
		select {
		case id := <-srv.notifed:
			return id
		case <-time.After(5 * time.Second):
			t.Fatal("no notice")
		}
		return 0
	}
	answer := func(ch <-chan SecretAnswer) (SecretAnswer, bool) {
		select {
		case a, ok := <-ch:
			return a, ok
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
		return SecretAnswer{}, false
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, why := d.Ask(ctx, q)
	if ch == nil {
		t.Fatal(why)
	}
	id := next()
	forger, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer forger.Close()
	forger.Emit(notifPath, notifName+".ActionInvoked", id, "once")
	sc.Emit(notifPath, notifName+".ActionInvoked", id+100, "once") // another notice's
	sc.Emit(notifPath, notifName+".ActionInvoked", id, "default")  // no such button
	sc.Emit(notifPath, notifName+".ActionInvoked", id, "stop")
	if a, ok := answer(ch); !ok || a.Choice != ChoiceStop || a.By != WayDesktop {
		t.Errorf("answer %+v %v (a forged one counted?)", a, ok)
	}
	srv.mu.Lock()
	n := srv.notes[0]
	if n.app != "vmchamp" || n.icon != "dialog-password" || n.title != "vmchamp · app asks for gh" || n.body != "Machine app\ngh: <b>\nFile: /h/tok" ||
		!slices.Equal(n.actions, []string{"once", "Once", "10m", "10 min", "stop", "Until stop", "deny", "Deny"}) || n.urgency != 2 || n.timeout != 0 {
		t.Errorf("notice %+v", n)
	}
	srv.mu.Unlock()

	// Closed without a button: no.
	ch, _ = d.Ask(ctx, q)
	id = next()
	sc.Emit(notifPath, notifName+".NotificationClosed", id, uint32(2))
	if a, ok := answer(ch); !ok || a.Choice != ChoiceDeny || a.Note == "" {
		t.Errorf("closed: %+v %v", a, ok)
	}

	// Withdrawn: the channel closes, the notice is closed.
	ctx2, cancel2 := context.WithCancel(context.Background())
	ch, _ = d.Ask(ctx2, q)
	id = next()
	cancel2()
	if _, ok := answer(ch); ok {
		t.Error("an answer after withdrawing")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.mu.Lock()
		done := slices.Contains(srv.closed, id)
		srv.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not taken back")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Markup escaped where the server reads it; no buttons: not shown.
	srv.setCaps("actions", "body-markup")
	ch, _ = d.Ask(ctx, q)
	next()
	srv.mu.Lock()
	if b := srv.notes[len(srv.notes)-1].body; b != "Machine app\ngh: &lt;b&gt;\nFile: /h/tok" {
		t.Errorf("markup %q", b)
	}
	srv.mu.Unlock()
	srv.setCaps("body")
	if ch, why := d.Ask(ctx, q); ch != nil || why != "the notification server shows no buttons" {
		t.Errorf("no actions: %v %q", ch, why)
	}
}
