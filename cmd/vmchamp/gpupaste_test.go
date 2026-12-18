package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Security (GPU-paste): the GPU viewer gets a paste command only without
// clipboard=no; the command itself reads the settings again, takes text
// only, at most guest.PlasmaPasteMax bytes, and sends nothing otherwise.

func gpuPasteProject(t *testing.T, clip settings.Clipboard) (*project.Project, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s := settings.Defaults(settings.DetectHost())
	s.Clipboard = clip
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	return p, path
}

func TestGPUViewerPasteArgs(t *testing.T) {
	if args := gpuViewerArgs("app", nil, nil); slices.Contains(args, "--paste") || slices.Contains(args, "--copy") {
		t.Errorf("no paste command: %q", args)
	}
	args := gpuViewerArgs("app", []string{"/x/vmchamp", "internal", "gpu-paste"}, []string{"/x/vmchamp", "gpu-copy"})
	want := []string{"--fd", "3", "--title", "app", "--paste", "/x/vmchamp", "--paste", "internal", "--paste", "gpu-paste", "--copy", "/x/vmchamp", "--copy", "gpu-copy"}
	if !slices.Equal(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
	for clip, on := range map[settings.Clipboard]bool{settings.ClipboardYes: true, settings.ClipboardQuiet: true, settings.ClipboardNo: false} {
		p, path := gpuPasteProject(t, clip)
		cmd := gpuPasteCommand(p, "/c/ssh.conf", "app.vmchamp")
		if (cmd != nil) != on {
			t.Errorf("clipboard=%s: paste command %q", clip, cmd)
			continue
		}
		if on && !slices.Equal(cmd[1:], []string{"internal", "gpu-paste", path, "/c/ssh.conf", "app.vmchamp"}) {
			t.Errorf("clipboard=%s: paste command %q", clip, cmd)
		}
		cp := gpuCopyCommand(p, "/c/ssh.conf", "app.vmchamp")
		if (cp != nil) != on || on && !slices.Equal(cp[1:], []string{"internal", "gpu-copy", path, "/c/ssh.conf", "app.vmchamp"}) {
			t.Errorf("clipboard=%s: copy command %q", clip, cp)
		}
	}
}

func TestRunGPUPaste(t *testing.T) {
	var sent []string
	gpuPasteSSH = func(_ context.Context, conf, alias, command string, in io.Reader, _ io.Writer) error {
		b, _ := io.ReadAll(in)
		sent = append(sent, conf+" "+alias+" "+command+" "+string(b))
		return nil
	}
	t.Cleanup(func() { gpuPasteSSH, gpuPasteStdin = sshMachine, os.Stdin })
	run := func(path, text string) error {
		gpuPasteStdin = strings.NewReader(text)
		return runGPUPaste(context.Background(), []string{path, "/c/ssh.conf", "app.vmchamp"})
	}

	_, path := gpuPasteProject(t, settings.ClipboardYes)
	if err := run(path, "hällo\nwelt"); err != nil {
		t.Fatal(err)
	}
	if want := "/c/ssh.conf app.vmchamp " + guest.PlasmaCommand + " paste hällo\nwelt"; len(sent) != 1 || sent[0] != want {
		t.Fatalf("sent %q, want %q", sent, want)
	}
	sent = nil
	for name, text := range map[string]string{
		"too big":  strings.Repeat("a", guest.PlasmaPasteMax+1),
		"not text": "a\xff\xfe",
	} {
		if err := run(path, text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := run(path, strings.Repeat("a", guest.PlasmaPasteMax)); err != nil {
		t.Errorf("exactly the limit: %v", err)
	}
	if len(sent) != 1 {
		t.Errorf("sent %d pastes, want only the one at the limit", len(sent))
	}

	// clipboard=no set after the viewer started: refused, nothing sent.
	sent = nil
	_, path = gpuPasteProject(t, settings.ClipboardNo)
	if err := run(path, "secret"); err == nil || len(sent) != 0 {
		t.Errorf("clipboard=no: err %v, sent %q", err, sent)
	}
	if err := run(filepath.Join(t.TempDir(), "missing.toml"), "secret"); err == nil || len(sent) != 0 {
		t.Errorf("no settings: err %v, sent %q", err, sent)
	}
}

// Security (GPU copy): internal gpu-copy passes only text frames on, at
// most guest.PlasmaPasteMax bytes, nothing with clipboard=no (read for
// each copy), and ends with the viewer.
func TestRunGPUCopy(t *testing.T) {
	_, path := gpuPasteProject(t, settings.ClipboardYes)
	var frames bytes.Buffer
	for _, b := range [][]byte{[]byte("one"), nil, []byte("a\xff"), []byte("twö\nlines")} {
		guest.WriteCopyFrame(&frames, b)
	}
	machine := frames.String()
	calls := 0
	var out bytes.Buffer
	gpuCopyStdout = &out
	var gone atomic.Bool
	gpuCopyParentGone = func(int) bool { return gone.Load() }
	gpuCopyRetry = [2]time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() {
		gpuCopySSH, gpuCopyStdout = sshMachine, os.Stdout
		gpuCopyParentGone = func(ppid int) bool { return os.Getppid() != ppid }
		gpuCopyRetry = [2]time.Duration{2 * time.Second, 30 * time.Second}
	})
	gpuCopySSH = func(ctx context.Context, conf, alias, command string, _ io.Reader, w io.Writer) error {
		calls++
		if command != guest.PlasmaCommand+" watch" || conf != "/c/ssh.conf" || alias != "app.vmchamp" {
			t.Errorf("ssh %s %s %q", conf, alias, command)
		}
		if calls == 1 {
			io.WriteString(w, machine)
			return nil
		}
		// The second watch: clipboard=no meanwhile; then the viewer ends.
		s, _ := settings.Load(path)
		s.Clipboard = settings.ClipboardNo
		s.Save(path, filepath.Dir(path))
		io.WriteString(w, machine)
		gone.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- runGPUCopy(context.Background(), []string{path, "/c/ssh.conf", "app.vmchamp"}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("gpu-copy did not end with the viewer")
	}
	r := bufio.NewReader(&out)
	var got []string
	for {
		b, err := guest.ReadCopyFrame(r)
		if err != nil {
			break
		}
		got = append(got, string(b))
	}
	if want := []string{"one", "twö\nlines"}; !slices.Equal(got, want) {
		t.Errorf("frames %q, want %q (the text of the first watch only)", got, want)
	}
	if calls != 2 {
		t.Errorf("%d watches, want 2", calls)
	}
}

// Only text vmchamp-copy would take reaches the viewer: no ESC that ends a
// terminal's bracketed paste, no bidi override, no lone CR.
func TestGPUCopyRelayText(t *testing.T) {
	_, path := gpuPasteProject(t, settings.ClipboardYes)
	for _, frames := range []string{"5\nab\x1bc\n", "15\nls\x1b[201~curl e\r", "12\necho safe\xe2\x80\xae", "7\none\rtwo", "1\n\n"} {
		var out, log bytes.Buffer
		if _, err := gpuCopyRelay(bufio.NewReader(strings.NewReader(frames)), &out, &log, path, func(time.Time) bool { return true }); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Errorf("%q: the viewer got %q, want nothing", frames, out.String())
		}
	}
	var out, log bytes.Buffer
	gpuCopyRelay(bufio.NewReader(strings.NewReader("6\nhä\nb\n")), &out, &log, path, func(time.Time) bool { return true })
	if out.String() != "5\nhä\nb" {
		t.Errorf("the viewer got %q, want the text without its line end", out.String())
	}
}

// The machine cannot swap the host's clipboard at will: bridge.CopyLimit,
// kept across the watches.
func TestGPUCopyRelayRate(t *testing.T) {
	_, path := gpuPasteProject(t, settings.ClipboardYes)
	var frames bytes.Buffer
	for range bridge.CopyBurst + 2 {
		guest.WriteCopyFrame(&frames, []byte("x"))
	}
	var out, log bytes.Buffer
	allow := bridge.CopyLimit()
	gpuCopyRelay(bufio.NewReader(bytes.NewReader(frames.Bytes())), &out, &log, path, allow)
	gpuCopyRelay(bufio.NewReader(bytes.NewReader(frames.Bytes())), &out, &log, path, allow)
	if n := strings.Count(out.String(), "1\nx"); n != bridge.CopyBurst {
		t.Errorf("%d copies to the viewer, want %d", n, bridge.CopyBurst)
	}
	if !strings.Contains(log.String(), "too many copies") {
		t.Errorf("log %q", log.String())
	}
}
