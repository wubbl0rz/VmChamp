package bridge

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
)

// AskCan says why Ask can show no buttons here (ErrNoButtons and why),
// nil if it can.
func (d *Desktop) AskCan(ctx context.Context) error {
	addr := d.busAddress()
	if addr == "" {
		return fmt.Errorf("%w: no session bus", ErrNoButtons)
	}
	ctx, cancel := context.WithTimeout(ctx, noticeWait)
	defer cancel()
	c, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("%w: the session bus does not answer", ErrNoButtons)
	}
	defer c.Close()
	return askCaps(ctx, godbus{c})
}

// askCaps is nil if the bus has a notification server with "actions".
func askCaps(ctx context.Context, g godbus) error {
	has, err := g.HasOwner(ctx)
	if err == nil && !has {
		has, err = g.Activatable(ctx)
	}
	if err != nil || !has {
		return fmt.Errorf("%w: no notification server", ErrNoButtons)
	}
	caps, err := g.Caps(ctx)
	if err != nil {
		return fmt.Errorf("%w: the notification server does not answer", ErrNoButtons)
	}
	if !slices.Contains(caps, "actions") {
		return ErrNoButtons
	}
	return nil
}

// Ask shows title and body as a notification with buttons (key, label
// each) on the desktop's notification server and is the key of the one
// pressed: Dismissed when the user closed it, "" when it expired or
// closed otherwise, ErrNoButtons where the server has no "actions" or
// there is none. It waits until ctx ends, then closes the notification.
// A connection of its own: the signals of the answer come on it.
func (d *Desktop) Ask(ctx context.Context, title, body string, buttons [][2]string) (string, error) {
	addr := d.busAddress()
	if addr == "" {
		return "", ErrNoButtons
	}
	cctx, cancel := context.WithTimeout(ctx, noticeWait)
	c, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		cancel()
		return "", fmt.Errorf("%w: the session bus does not answer: %s", ErrNoButtons, oneLine(err))
	}
	defer c.Close()
	g := godbus{c}
	if err := askCaps(cctx, g); err != nil {
		cancel()
		return "", err
	}
	caps, _ := g.Caps(cctx)
	if slices.Contains(caps, "body-markup") {
		title, body = escapeMarkup(title), escapeMarkup(body)
	}
	if err := c.AddMatchSignalContext(cctx, dbus.WithMatchObjectPath(notifPath), dbus.WithMatchInterface(notifName)); err != nil {
		cancel()
		return "", err
	}
	sigs := make(chan *dbus.Signal, 16)
	c.Signal(sigs)
	var acts []string
	for _, b := range buttons {
		acts = append(acts, b[0], b[1])
	}
	// urgency critical: the question stays until answered (most servers).
	hints := map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(2))}
	timeout := int32(0)
	if dl, ok := ctx.Deadline(); ok {
		timeout = int32(time.Until(dl) / time.Millisecond)
	}
	var id uint32
	err = c.Object(notifName, notifPath).CallWithContext(cctx, notifName+".Notify", 0,
		"vmchamp", uint32(0), "", title, body, acts, hints, timeout).Store(&id)
	cancel()
	if err != nil {
		return "", fmt.Errorf("the notification server refused: %s", oneLine(err))
	}
	for {
		select {
		case <-ctx.Done():
			// A context of its own: ctx is done.
			closeCtx, cancel := context.WithTimeout(context.Background(), noticeWait)
			_ = c.Object(notifName, notifPath).CallWithContext(closeCtx, notifName+".CloseNotification", 0, id).Err
			cancel()
			return "", ctx.Err()
		case s, ok := <-sigs:
			if !ok {
				return "", nil
			}
			if len(s.Body) < 2 {
				continue
			}
			if sid, _ := s.Body[0].(uint32); sid != id {
				continue
			}
			switch s.Name {
			case notifName + ".ActionInvoked":
				key, _ := s.Body[1].(string)
				if slices.ContainsFunc(buttons, func(b [2]string) bool { return b[0] == key }) {
					return key, nil
				}
			case notifName + ".NotificationClosed":
				// Reason 2: dismissed by the user.
				if r, _ := s.Body[1].(uint32); r == 2 {
					return Dismissed, nil
				}
				return "", nil
			}
		}
	}
}
