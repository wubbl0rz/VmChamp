package secret

// The desktop's keyring over the Secret Service API (D-Bus): KWallet
// (ksecretd), KeePassXC, gnome-keyring, whichever owns
// org.freedesktop.secrets. Check only searches (attributes are not
// secret, and searching never unlocks); Read unlocks through the
// keyring's own prompt on the desktop, then gets the secret over a plain
// session on the user's session bus.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	ssName      = "org.freedesktop.secrets"
	ssPath      = dbus.ObjectPath("/org/freedesktop/secrets")
	ssIface     = "org.freedesktop.Secret.Service"
	itemIface   = "org.freedesktop.Secret.Item"
	collIface   = "org.freedesktop.Secret.Collection"
	promptIface = "org.freedesktop.Secret.Prompt"
	sessIface   = "org.freedesktop.Secret.Session"
	propsGet    = "org.freedesktop.DBus.Properties.Get"
)

// keyringWait bounds a search and the calls that show nothing.
var keyringWait = 5 * time.Second

// ssSecret is the Secret Service's Secret struct.
type ssSecret struct {
	Session     dbus.ObjectPath
	Params      []byte
	Value       []byte
	ContentType string
}

type keyring struct {
	conn  *dbus.Conn
	svc   dbus.BusObject
	owner string
	end   context.CancelFunc // the connection's context
}

// openKeyring connects to the session bus and finds the Secret Service.
func (r Rules) openKeyring(ctx context.Context) (*keyring, error) {
	addr := ""
	if r.Bus != nil {
		addr = r.Bus()
	}
	if addr == "" {
		return nil, hostErr("no session bus: the keyring needs the desktop's")
	}
	// The connection outlives ctx a little, to take a prompt back
	// (Dismiss) when ctx ends; it never hangs for longer.
	lctx, end := context.WithTimeout(context.WithoutCancel(ctx), readWait+2*keyringWait)
	conn, err := dbus.Connect(addr, dbus.WithContext(lctx))
	if err != nil {
		end()
		return nil, hostErr("the session bus does not answer: %v", err)
	}
	k := &keyring{conn: conn, svc: conn.Object(ssName, ssPath), end: end}
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	defer cancel()
	// Activates it where the desktop starts it on demand.
	var v dbus.Variant
	if err := k.svc.CallWithContext(cctx, propsGet, 0, ssIface, "Collections").Store(&v); err != nil {
		k.close()
		return nil, hostErr("no keyring answers on the session bus (KWallet, KeePassXC or gnome-keyring as the Secret Service): %v", err)
	}
	if err := conn.BusObject().CallWithContext(cctx, "org.freedesktop.DBus.GetNameOwner", 0, ssName).Store(&k.owner); err != nil {
		k.close()
		return nil, hostErr("the keyring's name has no owner: %v", err)
	}
	return k, nil
}

func (k *keyring) close() {
	k.conn.Close()
	k.end()
}

// search is the items with all of attrs, unlocked and locked.
func (k *keyring) search(ctx context.Context, attrs map[string]string) (unlocked, locked []dbus.ObjectPath, err error) {
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	defer cancel()
	if err := k.svc.CallWithContext(cctx, ssIface+".SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil {
		return nil, nil, hostErr("searching the keyring: %v", err)
	}
	return unlocked, locked, nil
}

// lockedCollections are the keyring's collections that are locked.
func (k *keyring) lockedCollections(ctx context.Context) ([]dbus.ObjectPath, error) {
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	defer cancel()
	var v dbus.Variant
	if err := k.svc.CallWithContext(cctx, propsGet, 0, ssIface, "Collections").Store(&v); err != nil {
		return nil, hostErr("the keyring's collections: %v", err)
	}
	cs, _ := v.Value().([]dbus.ObjectPath)
	var out []dbus.ObjectPath
	for _, c := range cs {
		var l dbus.Variant
		if err := k.conn.Object(ssName, c).CallWithContext(cctx, propsGet, 0, collIface, "Locked").Store(&l); err != nil {
			continue
		}
		if b, _ := l.Value().(bool); b {
			out = append(out, c)
		}
	}
	return out, nil
}

// unlock unlocks objs, through the keyring's prompt if it wants one.
func (k *keyring) unlock(ctx context.Context, objs []dbus.ObjectPath) error {
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	defer cancel()
	var done []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := k.svc.CallWithContext(cctx, ssIface+".Unlock", 0, objs).Store(&done, &prompt); err != nil {
		return hostErr("unlocking the keyring: %v", err)
	}
	if prompt == "" || prompt == "/" {
		return nil
	}
	return k.prompt(ctx, prompt)
}

// prompt shows the keyring's prompt p and waits for it to complete; a
// dismissed prompt or ctx ending first is an error.
func (k *keyring) prompt(ctx context.Context, p dbus.ObjectPath) error {
	if err := k.conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(k.owner), dbus.WithMatchObjectPath(p),
		dbus.WithMatchInterface(promptIface), dbus.WithMatchMember("Completed")); err != nil {
		return hostErr("the session bus refused: %v", err)
	}
	sigs := make(chan *dbus.Signal, 8)
	k.conn.Signal(sigs)
	defer k.conn.RemoveSignal(sigs)
	obj := k.conn.Object(ssName, p)
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	err := obj.CallWithContext(cctx, promptIface+".Prompt", 0, "").Err
	cancel()
	if err != nil {
		return hostErr("the keyring's prompt: %v", err)
	}
	for {
		select {
		case s, ok := <-sigs:
			if !ok {
				// The connection ended (the bus or the keyring went away).
				return hostErr("the keyring went away while it asked to unlock")
			}
			if s == nil || s.Path != p || s.Name != promptIface+".Completed" || s.Sender != k.owner || len(s.Body) == 0 {
				continue
			}
			if dismissed, _ := s.Body[0].(bool); dismissed {
				return hostErr("the keyring was not unlocked (the prompt was cancelled)")
			}
			return nil
		case <-ctx.Done():
			dctx, cancel := context.WithTimeout(context.Background(), time.Second)
			obj.CallWithContext(dctx, promptIface+".Dismiss", 0)
			cancel()
			return hostErr("the keyring was not unlocked in %s", readWait)
		}
	}
}

// get is the secret of item, over a plain session.
func (k *keyring) get(ctx context.Context, item dbus.ObjectPath) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, keyringWait)
	defer cancel()
	var out dbus.Variant
	var sess dbus.ObjectPath
	if err := k.svc.CallWithContext(cctx, ssIface+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&out, &sess); err != nil {
		return nil, hostErr("opening a session with the keyring: %v", err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		k.conn.Object(ssName, sess).CallWithContext(c, sessIface+".Close", 0)
	}()
	var s ssSecret
	// The whole read's time: a keyring may ask the user to allow the
	// access before it answers.
	if err := k.conn.Object(ssName, item).CallWithContext(ctx, itemIface+".GetSecret", 0, sess).Store(&s); err != nil {
		return nil, hostErr("reading the keyring item: %v", err)
	}
	return s.Value, nil
}

// attrText is attrs for errors: "Title=npm, UserName=me".
func attrText(attrs map[string]string) string {
	return strings.ReplaceAll(strings.TrimPrefix(KeyringRef(attrs), PrefixKeyring), ",", ", ")
}

// keyringCheck: one item has attrs, or none is seen while a collection
// is locked (its items may show only once unlocked). Never unlocks.
func (r Rules) keyringCheck(attrs map[string]string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*keyringWait)
	defer cancel()
	k, err := r.openKeyring(ctx)
	if err != nil {
		return err
	}
	defer k.close()
	u, l, err := k.search(ctx, attrs)
	if err != nil {
		return err
	}
	switch n := len(u) + len(l); {
	case n == 1:
		return nil
	case n > 1:
		return hostErr("%d keyring items have %s: name more attributes", n, attrText(attrs))
	}
	lc, err := k.lockedCollections(ctx)
	if err != nil {
		return err
	}
	if len(lc) > 0 {
		return nil
	}
	return hostErr("no keyring item has %s", attrText(attrs))
}

// keyringRead unlocks what it must (the keyring asks on the desktop) and
// reads the one item with attrs.
func (r Rules) keyringRead(ctx context.Context, attrs map[string]string) ([]byte, error) {
	k, err := r.openKeyring(ctx)
	if err != nil {
		return nil, err
	}
	defer k.close()
	u, l, err := k.search(ctx, attrs)
	if err != nil {
		return nil, err
	}
	if len(u)+len(l) == 0 {
		lc, err := k.lockedCollections(ctx)
		if err != nil {
			return nil, err
		}
		if len(lc) > 0 {
			if err := k.unlock(ctx, lc); err != nil {
				return nil, err
			}
			if u, l, err = k.search(ctx, attrs); err != nil {
				return nil, err
			}
		}
	}
	switch n := len(u) + len(l); {
	case n == 0:
		return nil, hostErr("no keyring item has %s", attrText(attrs))
	case n > 1:
		return nil, hostErr("%d keyring items have %s: name more attributes", n, attrText(attrs))
	}
	item := slices.Concat(u, l)[0]
	if len(l) == 1 {
		if err := k.unlock(ctx, l); err != nil {
			return nil, err
		}
	}
	b, err := k.get(ctx, item)
	if err != nil {
		return nil, err
	}
	switch {
	case len(b) == 0:
		return nil, hostErr("the keyring item with %s is empty", attrText(attrs))
	case len(b) > MaxSecret:
		clear(b)
		return nil, hostErr("the keyring item with %s is larger than %d KiB", attrText(attrs), MaxSecret>>10)
	}
	return b, nil
}
