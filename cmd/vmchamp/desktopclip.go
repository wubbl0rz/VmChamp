package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// The clipboard of the desktop on a vm's own screen (guest/clipwire.go):
// vmchamp-gpuview runs internal desktop-clip for as long as its window is
// open, which runs vmchamp-desktop clipboard in the machine over ssh and
// relays the frames. It lets through only the host's pastes into the
// machine (UTF-8, at most guest.ClipMax bytes) and the machine's copies
// that vmchamp-copy would take (bridge.CheckText, bridge.CopyLimit); the viewer keeps a copy
// only while its window has the keyboard focus. None with clipboard=no.

// desktopClipCommand is the viewer's clipboard command for p (internal
// desktop-clip), none with clipboard=no.
func desktopClipCommand(p *project.Project, conf, alias string) []string {
	if desktopClipOff(p) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	return []string{exe, "internal", "desktop-clip", path, conf, alias}
}

// clipOffAt tells whether the settings at path say clipboard=no; settings
// it cannot read count as no.
func clipOffAt(path string) bool {
	s, err := settings.Load(path)
	return err != nil || (s != nil && s.Clipboard == settings.ClipboardNo)
}

// desktopClipSSH runs the machine's end (sshMachine), desktopClipStdin and
// desktopClipStdout are the viewer's; tests replace them.
var (
	desktopClipSSH              = sshMachine
	desktopClipStdin  io.Reader = os.Stdin
	desktopClipStdout io.Writer = os.Stdout
)

// runDesktopClip is internal desktop-clip SETTINGS CONF ALIAS (see the
// top). The settings are read when it starts: clipboard=no refuses it.
func runDesktopClip(ctx context.Context, args []string) error {
	fl := newFlags("internal desktop-clip")
	parseFlags(fl, args)
	if fl.NArg() != 3 {
		commandError(fl.Name(), "want SETTINGS CONF ALIAS")
	}
	// Settings gone (the machine removed): refused too.
	if _, err := os.Stat(fl.Arg(0)); err != nil {
		return fmt.Errorf("clipboard: the machine's settings: %w", err)
	}
	if clipOffAt(fl.Arg(0)) {
		return errors.New("clipboard: the machine's setting clipboard is no")
	}
	return desktopClipRelay(ctx, fl.Arg(1), fl.Arg(2), desktopClipStdin, desktopClipStdout, os.Stderr)
}

// desktopClipRelay relays frames between the viewer (from, to) and the
// machine until either ends; what it drops it says on log.
func desktopClipRelay(ctx context.Context, conf, alias string, from io.Reader, to, log io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var mu sync.Mutex
	allow := bridge.CopyLimit()
	toViewer := func(f guest.ClipFrame) error {
		mu.Lock()
		defer mu.Unlock()
		return guest.WriteClipFrame(to, f)
	}
	sshDone := make(chan error, 1)
	go func() {
		err := desktopClipSSH(ctx, conf, alias, guest.DesktopCommand+" clipboard", inR, outW)
		inR.Close()
		outW.Close()
		sshDone <- err
	}()
	// The viewer's pastes into the machine; its end ends the machine's
	// end (stdin closed), and with it this relay.
	go func() {
		defer inW.Close()
		for {
			f, err := guest.ReadClipFrame(from)
			if err != nil {
				if err != io.EOF {
					fmt.Fprintf(log, "clipboard: from the viewer: %v\n", err)
				}
				return
			}
			if f.Kind != guest.ClipPaste {
				fmt.Fprintf(log, "clipboard: dropped a frame %q from the viewer\n", f.Kind)
				continue
			}
			if err := guest.ClipTextOK(f.Data); err != nil {
				toViewer(guest.ClipFrame{Kind: guest.ClipErr, ID: f.ID, Data: []byte("refused: " + err.Error())})
				continue
			}
			if guest.WriteClipFrame(inW, f) != nil {
				return
			}
		}
	}()
	for {
		f, err := guest.ReadClipFrame(outR)
		if err != nil {
			if err != io.EOF {
				fmt.Fprintf(log, "clipboard: from the machine: %v\n", err)
				cancel()
			}
			break
		}
		switch f.Kind {
		case guest.ClipOK:
			f.Data = nil
		case guest.ClipErr:
			f.Data = []byte(clipMessage(f.Data))
		case guest.ClipCopy:
			b, err := bridge.CheckText(f.Data)
			if err != nil {
				fmt.Fprintf(log, "clipboard: a copy in the machine not taken: %v\n", err)
				continue
			}
			if len(b) == 0 {
				continue
			}
			if !allow(time.Now()) {
				fmt.Fprintf(log, "clipboard: a copy in the machine not taken: %v\n", bridge.ErrCopyRate)
				continue
			}
			f.ID, f.Data = 0, b
		default:
			fmt.Fprintf(log, "clipboard: dropped a frame %q from the machine\n", f.Kind)
			continue
		}
		if toViewer(f) != nil {
			cancel()
			break
		}
	}
	outR.Close()
	return <-sshDone
}

// clipMessage is a message of the machine's for the viewer's log: one
// line of printable text, at most guest.ClipErrMax bytes.
func clipMessage(b []byte) string {
	s := strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(string(b), "?"))
	if len(s) > guest.ClipErrMax {
		s = strings.ToValidUTF8(s[:guest.ClipErrMax], "")
	}
	return s
}
