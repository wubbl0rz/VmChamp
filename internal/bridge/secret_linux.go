package bridge

import (
	"context"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
)

// The buttons of a secret question: key and label. No "default" action,
// so a click on the body allows nothing. Four (Plasma shows them all; a
// desktop that shows fewer leaves vmchamp secret pending for the rest).
var askActions = []string{string(ChoiceOnce), "Once", string(Choice10m), "10 min", string(ChoiceStop), "Until stop", string(ChoiceDeny), "Deny"}

// askWait bounds connecting and showing the question.
var askWait = 3 * time.Second

// Ask asks q on the desktop's notification server with buttons
// (SecretConfig.Ask), on a connection of its own and never replacing a
// notice of vmchamp-notify: a flood of those cannot take a question
// back. Critical urgency, so it stays until answered (and most servers
// show it over do-not-disturb); no timeout of the server's: it is taken
// back when ctx ends. The answer counts only from the notification
// server itself (the owner of its name, checked on every signal), for
// this notice's id. A close without a button is a no.
func (d *Desktop) Ask(ctx context.Context, q Question) (<-chan SecretAnswer, string) {
	addr := d.busAddress()
	if addr == "" {
		return nil, "no session bus"
	}
	cctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	conn, err := dbus.Connect(addr, dbus.WithContext(context.WithoutCancel(ctx)))
	if err != nil {
		return nil, "the session bus does not answer: " + oneLine(err)
	}
	fail := func(why string) (<-chan SecretAnswer, string) {
		conn.Close()
		return nil, why
	}
	var owner string
	if err := conn.BusObject().CallWithContext(cctx, "org.freedesktop.DBus.GetNameOwner", 0, notifName).Store(&owner); err != nil {
		return fail("no notification server on the session bus")
	}
	obj := conn.Object(notifName, notifPath)
	var caps []string
	if err := obj.CallWithContext(cctx, notifName+".GetCapabilities", 0).Store(&caps); err != nil {
		return fail("the notification server does not answer: " + oneLine(err))
	}
	if !slices.Contains(caps, "actions") {
		return fail("the notification server shows no buttons")
	}
	for _, member := range []string{"ActionInvoked", "NotificationClosed"} {
		if err := conn.AddMatchSignalContext(cctx, dbus.WithMatchSender(owner), dbus.WithMatchObjectPath(notifPath),
			dbus.WithMatchInterface(notifName), dbus.WithMatchMember(member)); err != nil {
			return fail("the session bus refused: " + oneLine(err))
		}
	}
	sigs := make(chan *dbus.Signal, 16)
	conn.Signal(sigs)
	title, body := AskText(q)
	if slices.Contains(caps, "body-markup") {
		body = escapeMarkup(body)
	}
	hints := map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(2))}
	var id uint32
	if err := obj.CallWithContext(cctx, notifName+".Notify", 0,
		"vmchamp", uint32(0), "dialog-password", title, body, askActions, hints, int32(0)).Store(&id); err != nil {
		return fail("the notification server refused: " + oneLine(err))
	}
	out := make(chan SecretAnswer, 1)
	go func() {
		defer conn.Close()
		defer close(out)
		withdraw := func() {
			wctx, cancel := context.WithTimeout(context.Background(), askWait)
			defer cancel()
			obj.CallWithContext(wctx, notifName+".CloseNotification", 0, id)
		}
		for {
			select {
			case <-ctx.Done():
				withdraw()
				return
			case sig, ok := <-sigs:
				if !ok {
					return
				}
				if sig.Sender != owner || sig.Path != notifPath || len(sig.Body) < 2 {
					continue
				}
				if n, _ := sig.Body[0].(uint32); n != id {
					continue
				}
				switch sig.Name {
				case notifName + ".ActionInvoked":
					key, _ := sig.Body[1].(string)
					switch c := Choice(key); c {
					case ChoiceOnce, Choice10m, ChoiceStop, ChoiceDeny:
						out <- SecretAnswer{Choice: c, By: WayDesktop}
						withdraw()
						return
					}
				case notifName + ".NotificationClosed":
					out <- SecretAnswer{Choice: ChoiceDeny, By: WayDesktop, Note: "the notice was closed"}
					return
				}
			}
		}
	}()
	return out, ""
}
