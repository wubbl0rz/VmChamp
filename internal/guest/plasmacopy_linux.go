package guest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// plasmaWatchPoll is how often an X session's clipboard is read (X has
// no watch xclip could wait on).
const plasmaWatchPoll = 500 * time.Millisecond

// plasmaWatch is vmchamp-plasma watch: each copy into the clipboard
// (CLIPBOARD, never the selection, PRIMARY) of the session on the GPU
// screen after its start, as a frame on w (WriteClipFrame); the host's
// viewer runs it (internal gpu-copy) while it shows the screen. The
// clipboard as it was at the start is not sent. Wayland: wl-paste
// --watch runs internal guest plasma copied for each copy, whose frames
// come here; X: xclip, read every plasmaWatchPoll. Ends when the session
// does, w is closed or the ssh that ran it ends.
func plasmaWatch(ctx context.Context, w io.Writer) error {
	// The ssh that ran it ended (its parent changed): w is gone, but a
	// write would only tell at the next copy.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ppid := os.Getppid()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if os.Getppid() != ppid {
				cancel()
				return
			}
		}
	}()
	if s := waylandSocket(runtimeDir()); s != "" {
		return watchWayland(ctx, w, s)
	}
	if d := xDisplay(xSocketDir); d != "" {
		return watchX(ctx, w, d)
	}
	return errors.New("copy: no desktop session on the GPU screen (no Wayland socket in " + runtimeDir() + ", no X display)")
}

func watchWayland(ctx context.Context, w io.Writer, sock string) error {
	path, err := exec.LookPath("wl-paste")
	if err != nil {
		return errors.New("copy: wl-paste is not installed (package wl-clipboard)")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := exec.CommandContext(ctx, path, "--no-newline", "--type", "text/plain;charset=utf-8", "--watch", self, "internal", "guest", "plasma", "copied")
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+runtimeDir(), "WAYLAND_DISPLAY="+sock)
	c.Stderr = os.Stderr
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("copy: wl-paste: %w", err)
	}
	err = forwardFrames(bufio.NewReader(out), w)
	cancel()
	werr := c.Wait()
	if err == nil || err == io.EOF {
		if werr != nil && ctx.Err() == nil {
			return fmt.Errorf("copy: wl-paste: %w", werr)
		}
		return nil
	}
	return err
}

// forwardFrames copies frames from r to w, but the first (the clipboard
// at the start) and those that are no text.
func forwardFrames(r *bufio.Reader, w io.Writer) error {
	for first := true; ; first = false {
		b, err := ReadClipFrame(r)
		if err != nil {
			return err
		}
		if first || b == nil {
			continue
		}
		if err := WriteClipFrame(w, b); err != nil {
			return err
		}
	}
}

// plasmaCopied is internal guest plasma copied, which wl-paste --watch
// runs for each copy: the copy on stdin (CLIPBOARD_STATE data; nil or
// sensitive: none), as a frame on stdout.
func plasmaCopied(in io.Reader, w io.Writer, state string) error {
	var b []byte
	if state == "data" {
		var err error
		if b, err = io.ReadAll(io.LimitReader(in, PlasmaPasteMax+1)); err != nil {
			return err
		}
	} else {
		io.Copy(io.Discard, in)
	}
	return WriteClipFrame(w, ClipText(b))
}

func watchX(ctx context.Context, w io.Writer, display string) error {
	path, err := exec.LookPath("xclip")
	if err != nil {
		return errors.New("copy: xclip is not installed (package xclip)")
	}
	home, _ := os.UserHomeDir()
	_, env, _ := pasteTool("", xSocketDir, home)
	read := func() []byte {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, path, "-o", "-selection", "clipboard", "-t", "UTF8_STRING")
		c.Env = append(os.Environ(), env...)
		out, err := c.Output()
		if err != nil {
			return nil
		}
		return out
	}
	last := read()
	t := time.NewTicker(plasmaWatchPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if xDisplay(xSocketDir) != display {
			return nil
		}
		b := read()
		if b == nil || bytes.Equal(b, last) {
			continue
		}
		last = b
		if b = ClipText(b); b == nil {
			continue
		}
		if err := WriteClipFrame(w, b); err != nil {
			return err
		}
	}
}
