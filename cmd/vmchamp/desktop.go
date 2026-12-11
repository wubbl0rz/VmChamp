package main

// vmchamp internal desktop NAME: the desktop proof of concept. It
// installs and starts a VNC desktop (Xvnc + IceWM + xterm) in the
// running machine, forwards its port to a free port on the host's
// localhost over ssh and opens TigerVNC's vncviewer on it (or says
// where to connect another viewer). The desktop keeps running when the
// viewer closes; --stop ends it. See plan.DesktopSession.

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// desktopWallpaper is the desktop's default background (the mascot in
// its box, docs assets wall-v3, 1920x1080 JPEG): --wallpaper replaces it.
//
//go:embed desktop-wallpaper.jpg
var desktopWallpaper []byte

// wallpaperExt is the machine's file ending for a wallpaper named name:
// .jpg for a JPEG, else .png.
func wallpaperExt(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		return ".jpg"
	}
	return ".png"
}

// desktopViewerArgs are vncviewer's options: the host's selected text
// (PRIMARY) stays on the host, only what is copied goes into the machine.
var desktopViewerArgs = []string{"-SendPrimary=0"}

func runDesktop(ctx context.Context, args []string) error {
	fl := newFlags("internal desktop")
	wallpaper := fl.String("wallpaper", "", "a picture (PNG, JPEG) on the host for the desktop's background (default: vmchamp's)")
	port := fl.Int("port", 0, "the host port of the forward (default: a free one)")
	stop := fl.Bool("stop", false, "stop the machine's desktop")
	noViewer := fl.Bool("no-viewer", false, "do not start vncviewer: forward until Ctrl+C")
	p, home, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	conf := sshConfigPath(home, p.Name)
	if _, err := os.Stat(conf); err != nil {
		return fmt.Errorf("%s has no ssh entry: vmchamp start %s first", p.Name, p.Name)
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	run := func(alias string, stdin io.Reader, command string) error {
		c := exec.CommandContext(ctx, ssh, "-F", conf, "-o", "BatchMode=yes", alias, command)
		c.Stdin, c.Stdout, c.Stderr = stdin, os.Stderr, os.Stderr
		return c.Run()
	}
	if *stop {
		return run(p.Name, strings.NewReader(plan.DesktopSession), "sh -s -- stop")
	}
	if err := run(p.Name+".root", strings.NewReader(plan.DesktopInstall), "sh -s"); err != nil {
		return fmt.Errorf("installing the desktop in %s: %w", p.Name, err)
	}
	var img io.Reader = bytes.NewReader(desktopWallpaper)
	dst := plan.DesktopWallpaper(".jpg")
	if *wallpaper != "" {
		f, err := os.Open(*wallpaper)
		if err != nil {
			return err
		}
		defer f.Close()
		img, dst = f, plan.DesktopWallpaper(wallpaperExt(*wallpaper))
	}
	if err := run(p.Name, img, "umask 077; cat > "+dst); err != nil {
		return fmt.Errorf("copying the wallpaper: %w", err)
	}
	wall := " " + dst
	if err := run(p.Name, strings.NewReader(plan.DesktopSession), "sh -s -- start"+wall); err != nil {
		return fmt.Errorf("starting the desktop in %s: %w", p.Name, err)
	}

	hostPort := *port
	if hostPort == 0 {
		if hostPort, err = freePort(); err != nil {
			return err
		}
	}
	addr := "127.0.0.1:" + strconv.Itoa(hostPort)
	fwd := exec.Command(ssh, "-F", conf, "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes", "-N",
		"-L", addr+":127.0.0.1:"+strconv.Itoa(plan.DesktopPort), p.Name)
	fwd.Stderr = os.Stderr
	if err := fwd.Start(); err != nil {
		return err
	}
	fwdDone := make(chan error, 1)
	go func() { fwdDone <- fwd.Wait() }()
	defer func() {
		_ = fwd.Process.Kill()
		<-fwdDone
	}()
	if err := waitDial(ctx, addr, fwdDone); err != nil {
		return err
	}

	viewer, verr := exec.LookPath("vncviewer")
	if *noViewer || verr != nil {
		if verr != nil && !*noViewer {
			fmt.Fprintln(os.Stderr, "warning: no vncviewer (TigerVNC) on this host")
		}
		fmt.Fprintf(os.Stderr, "desktop of %s at %s: vncviewer %s (any VNC viewer); Ctrl+C ends the forward\n", p.Name, addr, "127.0.0.1::"+strconv.Itoa(hostPort))
		select {
		case <-ctx.Done():
			return nil
		case err := <-fwdDone:
			fwdDone <- err
			return fmt.Errorf("the forward ended: %v", err)
		}
	}
	fmt.Fprintf(os.Stderr, "desktop of %s: vncviewer on %s (the desktop keeps running when it closes; --stop ends it)\n", p.Name, addr)
	v := exec.CommandContext(ctx, viewer, append(desktopViewerArgs, "127.0.0.1::"+strconv.Itoa(hostPort))...)
	v.Stdout, v.Stderr = io.Discard, io.Discard
	if err := v.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("vncviewer: %w", err)
	}
	return nil
}

// freePort is a free TCP port on the host's localhost, from the
// ephemeral range: none of bridge.KeptPorts is there.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// waitDial waits until addr takes a connection (the forward is up), for
// at most 10 s, or until the forward ends.
func waitDial(ctx context.Context, addr string, fwdDone chan error) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return nil
		}
		select {
		case err := <-fwdDone:
			fwdDone <- err
			return fmt.Errorf("the forward to %s ended: %v", addr, err)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return errors.New("the forward did not come up in 10 s")
		}
	}
}
