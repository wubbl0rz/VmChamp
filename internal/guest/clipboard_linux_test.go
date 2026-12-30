package guest

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// clipXvfb starts an Xvfb for the test and returns its display; skipped
// without Xvfb.
func clipXvfb(t *testing.T) string {
	t.Helper()
	xvfb, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("no Xvfb")
	}
	// -displayfd: Xvfb picks a free display and says which once it
	// takes clients.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(xvfb, "-displayfd", "3", "-nolisten", "tcp", "-ac", "-screen", "0", "64x64x24")
	cmd.ExtraFiles = []*os.File{w}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	got := make(chan string, 1)
	go func() {
		b := make([]byte, 16)
		n, _ := r.Read(b)
		got <- strings.TrimSpace(string(b[:n]))
	}()
	select {
	case n := <-got:
		if n == "" {
			t.Fatal("Xvfb did not start")
		}
		return ":" + n
	case <-time.After(10 * time.Second):
		t.Fatal("Xvfb did not start within 10s")
	}
	return ""
}

// clipPeer is a clipServe on the display with pipes for its frames. Each is
// a process of its own, as in a machine: xgb keeps the extensions' events in
// a global map without a lock, which a second connection writes while the
// first reads it.
type clipPeer struct {
	in     io.WriteCloser
	frames chan ClipFrame
	done   chan error
}

func startClipPeer(t *testing.T, display string) *clipPeer {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestClipPeerHelper$")
	cmd.Env = append(os.Environ(), clipPeerEnv+"="+display)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &clipPeer{in: in, frames: make(chan ClipFrame, 8), done: make(chan error, 1)}
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer close(p.frames)
		for {
			f, err := ReadClipFrame(out)
			if err != nil {
				return
			}
			p.frames <- f
		}
	}()
	gone := make(chan struct{})
	go func() { <-read; p.done <- cmd.Wait(); close(gone) }()
	t.Cleanup(func() {
		in.Close()
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
		}
	})
	return p
}

// clipPeerEnv is the display a clipPeer's process serves.
const clipPeerEnv = "CLIP_PEER_DISPLAY"

// TestClipPeerHelper is a clipPeer's process, no test.
func TestClipPeerHelper(t *testing.T) {
	display := os.Getenv(clipPeerEnv)
	if display == "" {
		return
	}
	out := os.Stdout
	os.Stdout = os.Stderr // the test binary's PASS is no frame
	if err := clipServe(display, os.Stdin, out); err != nil {
		t.Fatal(err)
	}
}

func (p *clipPeer) want(t *testing.T, kind byte, id uint32, data string) {
	t.Helper()
	select {
	case f, ok := <-p.frames:
		if !ok {
			t.Fatalf("no frame %q: the server ended: %v", kind, <-p.done)
		}
		if f.Kind != kind || f.ID != id || string(f.Data) != data {
			t.Fatalf("frame %q %d (%d bytes %.40q), want %q %d (%d bytes %.40q)", f.Kind, f.ID, len(f.Data), f.Data, kind, id, len(data), data)
		}
	case err := <-p.done:
		t.Fatalf("no frame %q: the server ended: %v", kind, err)
	case <-time.After(10 * time.Second):
		t.Fatalf("no frame %q within 10s", kind)
	}
}

// send writes f to the server, failing the test if it does not read it.
func (p *clipPeer) send(t *testing.T, f ClipFrame) {
	t.Helper()
	sent := make(chan error, 1)
	go func() { sent <- WriteClipFrame(p.in, f) }()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-p.done:
		t.Fatalf("the server ended: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the server read nothing within 10s")
	}
}

func (p *clipPeer) none(t *testing.T) {
	t.Helper()
	select {
	case f, ok := <-p.frames:
		if ok {
			t.Fatalf("unexpected frame %q (%.40q)", f.Kind, f.Data)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// primaryText is PRIMARY as a program on the display gets it.
func primaryText(t *testing.T, display string) string {
	t.Helper()
	c, err := xgb.NewConnDisplay(display)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	win, _ := xproto.NewWindowId(c)
	xproto.CreateWindow(c, 0, win, xproto.Setup(c).DefaultScreen(c).Root, 0, 0, 1, 1, 0, xproto.WindowClassInputOnly, 0, 0, nil)
	utf8, err := xproto.InternAtom(c, false, 11, "UTF8_STRING").Reply()
	if err != nil {
		t.Fatal(err)
	}
	xproto.ConvertSelection(c, win, xproto.AtomPrimary, utf8.Atom, utf8.Atom, xproto.TimeCurrentTime)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		ev, _ := c.PollForEvent()
		n, ok := ev.(xproto.SelectionNotifyEvent)
		if !ok {
			continue
		}
		if n.Property == 0 {
			return ""
		}
		r, err := xproto.GetProperty(c, true, win, utf8.Atom, xproto.GetPropertyTypeAny, 0, 1<<16).Reply()
		if err != nil {
			t.Fatal(err)
		}
		return string(r.Value)
	}
	t.Fatal("no answer for PRIMARY within 5s")
	return ""
}

// A paste from the host owns the CLIPBOARD; another program's copy comes
// out as ClipCopy, small and large (INCR both ways), and never our own.
func TestClipServe(t *testing.T) {
	d := clipXvfb(t)
	a := startClipPeer(t, d) // the viewer's
	b := startClipPeer(t, d) // stands in for a program that copies
	time.Sleep(200 * time.Millisecond)

	for i, text := range []string{"grüße äöü\nzwei", strings.Repeat("0123456789abcdeé", ClipMax/17), strings.Repeat("x", ClipMax)} {
		id := uint32(10 + i)
		b.send(t, ClipFrame{Kind: ClipPaste, ID: id, Data: []byte(text)})
		b.want(t, ClipOK, id, "")
		a.want(t, ClipCopy, 0, text)
		b.none(t) // its own paste does not come back
	}

	// The other way: the host's paste, fetched by the other program.
	text := "vom Mac: ß € 😀"
	a.send(t, ClipFrame{Kind: ClipPaste, ID: 7, Data: []byte(text)})
	a.want(t, ClipOK, 7, "")
	b.want(t, ClipCopy, 0, text)
	a.none(t)

	// Shift+Insert in some terminals pastes PRIMARY: the paste is there too.
	if got := primaryText(t, d); got != text {
		t.Fatalf("PRIMARY: %q, want %q", got, text)
	}

	// Refused: not UTF-8, a NUL.
	for _, bad := range []string{"\xff\xfe", "a\x00b"} {
		a.send(t, ClipFrame{Kind: ClipPaste, ID: 8, Data: []byte(bad)})
		select {
		case f := <-a.frames:
			if f.Kind != ClipErr || f.ID != 8 {
				t.Fatalf("%q: frame %q %d, want an error", bad, f.Kind, f.ID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%q: no answer", bad)
		}
	}
	b.none(t)

	// The end of stdin ends it.
	a.in.Close()
	select {
	case err := <-a.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not end with its stdin")
	}
}

func TestClipFrames(t *testing.T) {
	r, w := io.Pipe()
	go func() {
		WriteClipFrame(w, ClipFrame{Kind: ClipCopy, Data: []byte("hi")})
		w.Write([]byte{'Z', 0, 0, 0, 0, 0, 0, 0, 0})
		w.Close()
	}()
	if f, err := ReadClipFrame(r); err != nil || f.Kind != ClipCopy || string(f.Data) != "hi" {
		t.Fatalf("%v %v", f, err)
	}
	if _, err := ReadClipFrame(r); err == nil {
		t.Fatal("an unknown kind was read")
	}
	big := []byte{ClipCopy, 0, 0, 0, 0, 0, 0x10, 0, 1}
	if _, err := ReadClipFrame(strings.NewReader(string(big))); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("a frame over ClipMax: %v", err)
	}
	if err := WriteClipFrame(io.Discard, ClipFrame{Kind: ClipCopy, Data: make([]byte, ClipMax+1)}); err == nil {
		t.Fatal("wrote more than ClipMax")
	}
}
