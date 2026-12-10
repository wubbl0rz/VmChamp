package secret

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a dbus-daemon of the test's own and is its address.
func privateBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("no dbus-daemon")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "bus.conf")
	os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=`+filepath.Join(dir, "bus")+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o644)
	cmd := exec.Command("dbus-daemon", "--nofork", "--print-address", "--config-file="+conf)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	sc := bufio.NewScanner(stdout)
	if !sc.Scan() {
		t.Fatal("dbus-daemon printed no address")
	}
	return strings.TrimSpace(sc.Text())
}

// fakeSS is a Secret Service with one collection. hidden: a locked
// collection shows no items (as KeePassXC's locked database).
type fakeSS struct {
	conn    *dbus.Conn
	mu      sync.Mutex
	items   map[dbus.ObjectPath]*fakeItem
	locked  bool // the collection
	hidden  bool
	dismiss bool // the prompt is cancelled
	prompts int
}

type fakeItem struct {
	attrs  map[string]string
	value  string
	locked bool
}

const fakeColl = dbus.ObjectPath("/org/freedesktop/secrets/collection/login")

func (f *fakeSS) SearchItems(attrs map[string]string) ([]dbus.ObjectPath, []dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var u, l []dbus.ObjectPath
	if f.locked && f.hidden {
		return u, l, nil
	}
	for p, it := range f.items {
		match := true
		for k, v := range attrs {
			if it.attrs[k] != v {
				match = false
			}
		}
		switch {
		case !match:
		case it.locked || f.locked:
			l = append(l, p)
		default:
			u = append(u, p)
		}
	}
	return u, l, nil
}

func (f *fakeSS) Unlock(objs []dbus.ObjectPath) ([]dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	p := dbus.ObjectPath("/org/freedesktop/secrets/prompt/1")
	f.conn.Export(&fakePrompt{f: f, path: p, objs: objs}, p, promptIface)
	return nil, p, nil
}

func (f *fakeSS) OpenSession(alg string, in dbus.Variant) (dbus.Variant, dbus.ObjectPath, *dbus.Error) {
	if alg != "plain" {
		return dbus.MakeVariant(""), "/", dbus.NewError("org.freedesktop.DBus.Error.NotSupported", nil)
	}
	p := dbus.ObjectPath("/org/freedesktop/secrets/session/1")
	f.conn.Export(fakeSession{}, p, sessIface)
	return dbus.MakeVariant(""), p, nil
}

type fakeSession struct{}

func (fakeSession) Close() *dbus.Error { return nil }

type fakePrompt struct {
	f    *fakeSS
	path dbus.ObjectPath
	objs []dbus.ObjectPath
}

// Prompt "asks the user": unlocks objs (unless dismiss) and says so.
func (p *fakePrompt) Prompt(window string) *dbus.Error {
	f := p.f
	f.mu.Lock()
	f.prompts++
	dismissed := f.dismiss
	if !dismissed {
		for _, o := range p.objs {
			if o == fakeColl {
				f.locked = false
			}
			if it := f.items[o]; it != nil {
				it.locked = false
			}
		}
	}
	f.mu.Unlock()
	go func() {
		time.Sleep(20 * time.Millisecond)
		f.conn.Emit(p.path, promptIface+".Completed", dismissed, dbus.MakeVariant(p.objs))
	}()
	return nil
}

func (p *fakePrompt) Dismiss() *dbus.Error { return nil }

type fakeProps struct {
	f    *fakeSS
	coll bool
}

func (p fakeProps) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	switch {
	case !p.coll && iface == ssIface && prop == "Collections":
		return dbus.MakeVariant([]dbus.ObjectPath{fakeColl}), nil
	case p.coll && iface == collIface && prop == "Locked":
		return dbus.MakeVariant(p.f.locked), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

type fakeItemObj struct {
	f    *fakeSS
	path dbus.ObjectPath
}

func (o fakeItemObj) GetSecret(sess dbus.ObjectPath) (ssSecret, *dbus.Error) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	it := o.f.items[o.path]
	if it.locked || o.f.locked {
		return ssSecret{}, dbus.NewError("org.freedesktop.Secret.Error.IsLocked", nil)
	}
	return ssSecret{Session: sess, Value: []byte(it.value), ContentType: "text/plain"}, nil
}

// serveSS serves f's items on the bus at addr.
func serveSS(t *testing.T, addr string, f *fakeSS) {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	f.conn = c
	c.Export(f, ssPath, ssIface)
	c.Export(fakeProps{f: f}, ssPath, "org.freedesktop.DBus.Properties")
	c.Export(fakeProps{f: f, coll: true}, fakeColl, "org.freedesktop.DBus.Properties")
	for p := range f.items {
		c.Export(fakeItemObj{f: f, path: p}, p, itemIface)
	}
	if r, err := c.RequestName(ssName, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("name: %v %v", r, err)
	}
}

func newFake() *fakeSS {
	return &fakeSS{items: map[dbus.ObjectPath]*fakeItem{
		fakeColl + "/1": {attrs: map[string]string{"Title": "npm", "UserName": "me"}, value: "npm-token"},
		fakeColl + "/2": {attrs: map[string]string{"Title": "db", "UserName": "me"}, value: "db-pass", locked: true},
		fakeColl + "/3": {attrs: map[string]string{"Title": "db", "UserName": "other"}, value: "x"},
	}}
}

func keyringRules(addr string) Rules {
	return Rules{Bus: func() string { return addr }}
}

func readKeyring(r Rules, ref string) ([]byte, error) {
	e := Entry{Name: "x", From: ref}
	c, err := r.Check(e)
	if err != nil {
		return nil, err
	}
	return r.Read(context.Background(), e, c)
}

func TestKeyring(t *testing.T) {
	addr := privateBus(t)
	f := newFake()
	serveSS(t, addr, f)
	r := keyringRules(addr)

	// Unlocked: read without a prompt.
	if b, err := readKeyring(r, "keyring:Title=npm"); err != nil || string(b) != "npm-token" {
		t.Fatalf("%q %v", b, err)
	}
	// A locked item: Check shows no prompt, Read unlocks it through one.
	e := Entry{Name: "x", From: "keyring:Title=db,UserName=me"}
	c, err := r.Check(e)
	if err != nil || c.From != "keyring Title=db,UserName=me" || f.prompts != 0 {
		t.Fatalf("%+v %v, %d prompts", c, err, f.prompts)
	}
	if b, err := r.Read(context.Background(), e, c); err != nil || string(b) != "db-pass" || f.prompts != 1 {
		t.Fatalf("%q %v, %d prompts", b, err, f.prompts)
	}
	// Two items match, or none: refused, as a HostError.
	for ref, want := range map[string]string{"keyring:Title=db": "2 keyring items", "keyring:Title=nope": "no keyring item"} {
		_, err := readKeyring(r, ref)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", ref, err)
		}
		if _, ok := errors.AsType[*HostError](err); !ok {
			t.Errorf("%s: %v is no HostError", ref, err)
		}
	}
}

// A locked collection that hides its items (KeePassXC's locked
// database): Check lets it pass without a prompt, Read unlocks the
// collection, then finds the item.
func TestKeyringHidden(t *testing.T) {
	addr := privateBus(t)
	f := newFake()
	f.locked, f.hidden = true, true
	serveSS(t, addr, f)
	r := keyringRules(addr)
	e := Entry{Name: "x", From: "keyring:Title=npm"}
	c, err := r.Check(e)
	if err != nil || f.prompts != 0 {
		t.Fatalf("%v, %d prompts", err, f.prompts)
	}
	if b, err := r.Read(context.Background(), e, c); err != nil || string(b) != "npm-token" || f.prompts != 1 {
		t.Fatalf("%q %v, %d prompts", b, err, f.prompts)
	}
}

func TestKeyringDismissed(t *testing.T) {
	addr := privateBus(t)
	f := newFake()
	f.dismiss = true
	serveSS(t, addr, f)
	_, err := readKeyring(keyringRules(addr), "keyring:Title=db,UserName=me")
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("%v", err)
	}
}

func TestKeyringNone(t *testing.T) {
	if _, err := readKeyring(Rules{}, "keyring:Title=x"); err == nil || !strings.Contains(err.Error(), "no session bus") {
		t.Errorf("no bus: %v", err)
	}
	addr := privateBus(t)
	if _, err := readKeyring(keyringRules(addr), "keyring:Title=x"); err == nil || !strings.Contains(err.Error(), "no keyring answers") {
		t.Errorf("no service: %v", err)
	}
}
