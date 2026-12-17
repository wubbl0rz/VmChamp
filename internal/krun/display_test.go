package krun

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The numbers are those of the viewer's header.
func TestDisplayProtoHeader(t *testing.T) {
	b, err := os.ReadFile("../../tools/gpuview/krun_display.h")
	if err != nil {
		t.Fatal(err)
	}
	h := string(b)
	num := func(re string) int {
		m := regexp.MustCompile(re).FindStringSubmatch(h)
		if m == nil {
			t.Fatalf("no %s in krun_display.h", re)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if v := num(`#define KD_VERSION (\d+)`); v != kdVersion {
		t.Errorf("KD_VERSION %d, Go %d", v, kdVersion)
	}
	if v := num(`#define KD_ABS_MAX (\d+)`); v != AbsMax {
		t.Errorf("KD_ABS_MAX %d, Go %d", v, AbsMax)
	}
	// The enums: names in order, numbers as C counts them.
	enum := func(first string) map[string]int {
		m := regexp.MustCompile(`enum \{([^}]*\b` + first + `\b[^}]*)\}`).FindStringSubmatch(h)
		if m == nil {
			t.Fatalf("no enum with %s", first)
		}
		out := map[string]int{}
		n := 0
		for _, f := range regexp.MustCompile(`(KD_\w+)(?:\s*=\s*(\d+))?`).FindAllStringSubmatch(m[1], -1) {
			if f[2] != "" {
				n, _ = strconv.Atoi(f[2])
			}
			out[f[1]] = n
			n++
		}
		return out
	}
	types := enum("KD_HELLO")
	for name, v := range map[string]int{"KD_HELLO": kdHello, "KD_SCANOUT": kdScanout, "KD_UPDATE": kdUpdate,
		"KD_DISABLE": kdDisable, "KD_KEY": kdKey, "KD_ABS": kdAbs, "KD_BUTTON": kdButton, "KD_WHEEL": kdWheel, "KD_SIZE": kdSize} {
		if got, ok := types[name]; !ok || got != v {
			t.Errorf("%s: header %d (%v), Go %d", name, got, ok, v)
		}
	}
	btn := enum("KD_BTN_LEFT")
	for name, v := range map[string]int{"KD_BTN_LEFT": BtnLeft, "KD_BTN_RIGHT": BtnRight, "KD_BTN_MIDDLE": BtnMiddle, "KD_BTN_SIDE": BtnSide, "KD_BTN_EXTRA": BtnExtra} {
		if got, ok := btn[name]; !ok || got != v {
			t.Errorf("%s: header %d (%v), Go %d", name, got, ok, v)
		}
	}
	if len(btn) != btnCount {
		t.Errorf("%d buttons in the header, Go %d", len(btn), btnCount)
	}
}

// fakeScreen is the gpu side of a test.
type fakeScreen struct {
	mu     sync.Mutex
	st     [MaxScanouts]Scanout
	mem    [MaxScanouts]*os.File
	r, w   *os.File
	events chan string
}

func newFakeScreen(t *testing.T) *fakeScreen {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return &fakeScreen{r: r, w: w, events: make(chan string, 100)}
}

func (f *fakeScreen) Take() [MaxScanouts]Scanout {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.st
	for i := range f.st {
		f.st[i].Damage = Rect{}
	}
	return st
}

func (f *fakeScreen) Mem(i int, gen uint64) (*os.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.st[i].Gen != gen || f.mem[i] == nil {
		return nil, errors.New("gone")
	}
	fd, err := unix.Dup(int(f.mem[i].Fd()))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "mem"), nil
}

func (f *fakeScreen) Changed() *os.File { return f.r }
func (f *fakeScreen) kick()             { f.w.Write([]byte{1}) }

func (f *fakeScreen) configure(t *testing.T, i int, w, h uint32, content string) {
	m, err := os.CreateTemp(t.TempDir(), "mem")
	if err != nil {
		t.Fatal(err)
	}
	m.WriteString(content)
	t.Cleanup(func() {
		f.mu.Lock()
		m.Close()
		f.mu.Unlock()
	})
	f.mu.Lock()
	f.mem[i] = m
	f.st[i] = Scanout{Gen: f.st[i].Gen + 1, On: true, W: w, H: h, Stride: w * 4, Format: 2}
	f.mu.Unlock()
	f.kick()
}

func (f *fakeScreen) damage(i int, r Rect) {
	f.mu.Lock()
	f.st[i].Damage = f.st[i].Damage.Union(r)
	f.mu.Unlock()
	f.kick()
}

func (f *fakeScreen) disable(i int) {
	f.mu.Lock()
	f.st[i].On = false
	f.mu.Unlock()
	f.kick()
}

func (f *fakeScreen) Key(code uint16, down bool) {
	f.events <- "key " + strconv.Itoa(int(code)) + " " + strconv.FormatBool(down)
}
func (f *fakeScreen) Abs(x, y uint32) {
	f.events <- "abs " + strconv.Itoa(int(x)) + " " + strconv.Itoa(int(y))
}
func (f *fakeScreen) Button(b int, down bool) {
	f.events <- "button " + strconv.Itoa(b) + " " + strconv.FormatBool(down)
}
func (f *fakeScreen) Wheel(dy, dx int32) {
	f.events <- "wheel " + strconv.Itoa(int(dy)) + " " + strconv.Itoa(int(dx))
}
func (f *fakeScreen) Resize(w, h uint32) {
	f.events <- "resize " + strconv.Itoa(int(w)) + " " + strconv.Itoa(int(h))
}

func (f *fakeScreen) event(t *testing.T) string {
	t.Helper()
	select {
	case e := <-f.events:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return ""
	}
}

func serveTestDisplay(t *testing.T, s Screen) string {
	p := filepath.Join(t.TempDir(), "d.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go ServeDisplay(l, s)
	return p
}

type viewer struct {
	t *testing.T
	c *net.UnixConn
}

func dialViewer(t *testing.T, p string) *viewer {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &viewer{t, c}
}

// next is the next message and the content of the fd that came with it.
func (v *viewer) next() (kdMsg, string) {
	v.t.Helper()
	v.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b := make([]byte, kdMsgLen)
	oob := make([]byte, 64)
	n, oobn, _, _, err := v.c.ReadMsgUnix(b, oob)
	if err != nil || n != kdMsgLen {
		v.t.Fatalf("read: %d %v", n, err)
	}
	m, _ := readMsg(bytesReader(b))
	content := ""
	if oobn > 0 {
		cm, err := unix.ParseSocketControlMessage(oob[:oobn])
		if err != nil || len(cm) != 1 {
			v.t.Fatalf("oob: %v", err)
		}
		fds, err := unix.ParseUnixRights(&cm[0])
		if err != nil || len(fds) != 1 {
			v.t.Fatalf("fds %v %v", fds, err)
		}
		f := os.NewFile(uintptr(fds[0]), "mem")
		var buf [64]byte
		k, _ := f.ReadAt(buf[:], 0)
		content = string(buf[:k])
		f.Close()
	}
	return m, content
}

func (v *viewer) send(m kdMsg) {
	if _, err := v.c.Write(m.bytes()); err != nil {
		v.t.Fatal(err)
	}
}

type byteReader struct{ b []byte }

func (r *byteReader) Read(p []byte) (int, error) {
	n := copy(p, r.b)
	r.b = r.b[n:]
	if n == 0 {
		return 0, os.ErrClosed
	}
	return n, nil
}

func bytesReader(b []byte) *byteReader { return &byteReader{b} }

func TestDisplayFrames(t *testing.T) {
	s := newFakeScreen(t)
	s.configure(t, 0, 640, 480, "frame one")
	p := serveTestDisplay(t, s)
	time.Sleep(100 * time.Millisecond) // the server has taken the first state

	v := dialViewer(t, p)
	if m, _ := v.next(); m.Type != kdHello || m.A != kdVersion || m.B != MaxScanouts {
		t.Fatalf("hello %+v", m)
	}
	m, mem := v.next()
	if m != (kdMsg{Type: kdScanout, A: 0, B: 640, C: 480, D: 2560, E: 2}) || mem != "frame one" {
		t.Fatalf("scanout %+v %q", m, mem)
	}
	// Damage, merged while not sent, clipped to the frame.
	s.damage(0, Rect{600, 10, 100, 5})
	if m, _ := v.next(); m != (kdMsg{Type: kdUpdate, A: 0, B: 600, C: 10, D: 40, E: 5}) {
		t.Fatalf("update %+v", m)
	}
	// A new configuration: new memory.
	s.configure(t, 0, 800, 600, "frame two")
	if m, mem := v.next(); m.Type != kdScanout || m.B != 800 || mem != "frame two" {
		t.Fatalf("scanout 2 %+v %q", m, mem)
	}
	s.disable(0)
	if m, _ := v.next(); m != (kdMsg{Type: kdDisable, A: 0}) {
		t.Fatalf("disable %+v", m)
	}

	// A second viewer replaces the first and gets the whole screen.
	s.configure(t, 0, 640, 480, "frame three")
	v.next()
	v2 := dialViewer(t, p)
	v2.next()
	if m, mem := v2.next(); m.Type != kdScanout || mem != "frame three" {
		t.Fatalf("second viewer %+v %q", m, mem)
	}
	v.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var b [kdMsgLen]byte
	if _, err := v.c.Read(b[:]); err == nil {
		t.Error("the first viewer is still connected")
	}
}

func TestDisplayInput(t *testing.T) {
	s := newFakeScreen(t)
	v := dialViewer(t, serveTestDisplay(t, s))
	v.next() // hello
	for _, c := range []struct {
		m    kdMsg
		want string
	}{
		{kdMsg{Type: kdKey, A: 30, B: 1}, "key 30 true"},
		{kdMsg{Type: kdKey, A: 30, B: 0}, "key 30 false"},
		{kdMsg{Type: kdAbs, A: 100, B: 99999}, "abs 100 32767"},
		{kdMsg{Type: kdButton, A: BtnRight, B: 1}, "button 1 true"},
		{kdMsg{Type: kdWheel, A: uint32(0xffffffff), B: 1}, "wheel -1 1"},
		{kdMsg{Type: kdSize, A: 100, B: 99999}, "resize 640 8192"},
		{kdMsg{Type: kdSize}, "resize 0 0"},
	} {
		v.send(c.m)
		if got := s.event(t); got != c.want {
			t.Errorf("%+v: %s, want %s", c.m, got, c.want)
		}
	}
	// Nonsense ends the viewer's connection, nothing reaches the guest.
	for _, m := range []kdMsg{{Type: kdKey, A: 0, B: 1}, {Type: kdKey, A: 256, B: 1}, {Type: kdButton, A: btnCount}, {Type: 99}} {
		v = dialViewer(t, serveTestDisplay(t, s))
		v.next()
		v.send(m)
		v.c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var b [kdMsgLen]byte
		if _, err := v.c.Read(b[:]); err == nil {
			t.Errorf("%+v: still connected", m)
		}
	}
	select {
	case e := <-s.events:
		t.Errorf("reached the guest: %s", e)
	default:
	}
}

func TestPeerUID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go net.Dial("unix", p)
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if uid, err := peerUID(c); err != nil || uid != os.Getuid() {
		t.Errorf("peerUID %d %v", uid, err)
	}
}
