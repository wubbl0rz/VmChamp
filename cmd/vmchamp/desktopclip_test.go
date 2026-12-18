package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Security (desktop clipboard on a Mac vm's screen): the viewer gets a
// clipboard command only without clipboard=no, the command reads the
// settings again, lets through only text pastes into the machine and only
// the machine's copies vmchamp-copy would take (no control characters that
// could end a terminal's bracketed paste, no invisible ones).

func desktopClipProject(t *testing.T, clip settings.Clipboard) (*project.Project, string) {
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

func TestScreenViewerClipArgs(t *testing.T) {
	if args := screenViewerArgs("/s", "app", nil); !slices.Contains(args, "--no-clipboard") || slices.Contains(args, "--clip") {
		t.Errorf("no clipboard command: %q", args)
	}
	args := screenViewerArgs("/s", "app", []string{"/x/vmchamp", "internal", "desktop-clip"})
	want := []string{"--krun", "/s", "--title", "app", "--clip", "/x/vmchamp", "--clip", "internal", "--clip", "desktop-clip"}
	if !slices.Equal(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
	for _, clip := range settings.Clipboards {
		p, path := desktopClipProject(t, clip)
		cmd := desktopClipCommand(p, "/c/ssh.conf", "app.vmchamp")
		if on := clip != settings.ClipboardNo; on != (cmd != nil) {
			t.Errorf("clipboard=%s: command %q", clip, cmd)
		} else if on && !slices.Equal(cmd[1:], []string{"internal", "desktop-clip", path, "/c/ssh.conf", "app.vmchamp"}) {
			t.Errorf("clipboard=%s: command %q", clip, cmd)
		}
	}
}

// fakeClipMachine stands in for vmchamp-desktop clipboard: it sends the
// copies first, then answers each paste ClipOK (and records it).
func fakeClipMachine(t *testing.T, copies []string, pastes *[]string, command *string) {
	t.Helper()
	desktopClipSSH = func(_ context.Context, conf, alias, cmd string, in io.Reader, out io.Writer) error {
		*command = conf + " " + alias + " " + cmd
		for _, c := range copies {
			if err := guest.WriteClipFrame(out, guest.ClipFrame{Kind: guest.ClipCopy, Data: []byte(c)}); err != nil {
				return err
			}
		}
		for {
			f, err := guest.ReadClipFrame(in)
			if err != nil {
				return nil
			}
			*pastes = append(*pastes, string(f.Data))
			guest.WriteClipFrame(out, guest.ClipFrame{Kind: guest.ClipOK, ID: f.ID})
		}
	}
	t.Cleanup(func() { desktopClipSSH, desktopClipStdin, desktopClipStdout = sshMachine, os.Stdin, os.Stdout })
}

func readFrames(t *testing.T, b []byte) []guest.ClipFrame {
	t.Helper()
	var fs []guest.ClipFrame
	r := bytes.NewReader(b)
	for {
		f, err := guest.ReadClipFrame(r)
		if err == io.EOF {
			return fs
		}
		if err != nil {
			t.Fatal(err)
		}
		fs = append(fs, f)
	}
}

func TestDesktopClipRelay(t *testing.T) {
	copies := []string{
		"hällo\nwelt\n",           // taken, the line end at the end cut
		"ls\x1b[201~; rm -rf ~\n", // ESC: would end a bracketed paste
		"echo safe\xe2\x80\xae",   // U+202E, a bidi override
		"one\rtwo",                // a lone CR is Enter in a terminal
		"\xc2\x9b201~",            // U+009B, C1's CSI
		"\n",                      // nothing left
		"€ 😀",
	}
	var pastes []string
	var command string
	fakeClipMachine(t, copies, &pastes, &command)
	_, path := desktopClipProject(t, settings.ClipboardYes)

	var in bytes.Buffer
	guest.WriteClipFrame(&in, guest.ClipFrame{Kind: guest.ClipPaste, ID: 1, Data: []byte("vom Mac äöü")})
	guest.WriteClipFrame(&in, guest.ClipFrame{Kind: guest.ClipPaste, ID: 2, Data: []byte("\xff\xfe")})
	guest.WriteClipFrame(&in, guest.ClipFrame{Kind: guest.ClipCopy, ID: 3, Data: []byte("not from the viewer")})
	guest.WriteClipFrame(&in, guest.ClipFrame{Kind: guest.ClipPaste, ID: 4, Data: []byte(strings.Repeat("a", guest.ClipMax))})
	var out bytes.Buffer
	desktopClipStdin, desktopClipStdout = &in, &out
	if err := runDesktopClip(context.Background(), []string{path, "/c/ssh.conf", "app.vmchamp"}); err != nil {
		t.Fatal(err)
	}
	if want := "/c/ssh.conf app.vmchamp " + guest.DesktopCommand + " clipboard"; command != want {
		t.Errorf("ran %q, want %q", command, want)
	}
	if len(pastes) != 2 || pastes[0] != "vom Mac äöü" || len(pastes[1]) != guest.ClipMax {
		t.Errorf("the machine got %d pastes, want the UTF-8 ones only", len(pastes))
	}
	var gotCopies []string
	answers := map[uint32]byte{}
	for _, f := range readFrames(t, out.Bytes()) {
		switch f.Kind {
		case guest.ClipCopy:
			gotCopies = append(gotCopies, string(f.Data))
		default:
			answers[f.ID] = f.Kind
		}
	}
	if want := []string{"hällo\nwelt", "€ 😀"}; !slices.Equal(gotCopies, want) {
		t.Errorf("copies to the host %q, want %q", gotCopies, want)
	}
	if answers[1] != guest.ClipOK || answers[2] != guest.ClipErr || answers[4] != guest.ClipOK || answers[3] != 0 {
		t.Errorf("answers %v", answers)
	}
}

func TestDesktopClipOff(t *testing.T) {
	ran := false
	desktopClipSSH = func(context.Context, string, string, string, io.Reader, io.Writer) error {
		ran = true
		return errors.New("ran")
	}
	t.Cleanup(func() { desktopClipSSH = sshMachine })
	_, path := desktopClipProject(t, settings.ClipboardNo)
	if err := runDesktopClip(context.Background(), []string{path, "c", "a"}); err == nil || ran {
		t.Errorf("clipboard=no: %v, ssh ran %v", err, ran)
	}
	if err := runDesktopClip(context.Background(), []string{filepath.Join(t.TempDir(), "gone.toml"), "c", "a"}); err == nil || ran {
		t.Errorf("settings gone: %v, ssh ran %v", err, ran)
	}
}

// The machine cannot swap the host's clipboard at will: bridge.CopyLimit.
func TestDesktopClipRelayRate(t *testing.T) {
	var copies []string
	for i := range bridge.CopyBurst + 2 {
		copies = append(copies, fmt.Sprint("copy ", i))
	}
	var pastes []string
	var command string
	fakeClipMachine(t, copies, &pastes, &command)
	var out, log bytes.Buffer
	if err := desktopClipRelay(context.Background(), "/c/ssh.conf", "app.vmchamp", bytes.NewReader(nil), &out, &log); err != nil {
		t.Fatal(err)
	}
	if n := len(readFrames(t, out.Bytes())); n != bridge.CopyBurst {
		t.Errorf("%d copies to the viewer, want %d", n, bridge.CopyBurst)
	}
	if !strings.Contains(log.String(), "too many copies") {
		t.Errorf("log %q", log.String())
	}
}
