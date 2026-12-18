package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pkg/sftp"

	"github.com/wubbl0rz/VmChamp/internal/nfsserve"
)

// runNFSServe is vmchamp internal nfs-serve --conf CONF --alias ALIAS
// REMOTE DIR (mounts open on a Mac): it serves the machine's dir REMOTE
// over SFTP (ssh to ALIAS of CONF) as NFSv3 on 127.0.0.1, mounts it at
// DIR, prints "ready" (or what failed) and serves until DIR is unmounted;
// if the machine goes (ssh ends) or a signal comes, it unmounts DIR.
func runNFSServe(ctx context.Context, args []string) error {
	fl := newFlags("internal nfs-serve")
	conf := fl.String("conf", "", "the ssh entry")
	alias := fl.String("alias", "", "its alias of the machine")
	parseFlags(fl, args)
	if fl.NArg() != 2 || *conf == "" || *alias == "" {
		commandError(fl.Name(), "want --conf, --alias, the machine dir and the host dir")
	}
	remote, dir := fl.Arg(0), fl.Arg(1)
	var out io.Writer = os.Stdout
	fail := func(err error) error {
		fmt.Fprintln(out, err)
		return err
	}
	ssh := exec.Command("ssh", "-F", *conf, "-o", "BatchMode=yes", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3", "-s", *alias, "sftp")
	ssh.Stderr = os.Stdout
	sw, err := ssh.StdinPipe()
	if err != nil {
		return fail(err)
	}
	sr, err := ssh.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if err := ssh.Start(); err != nil {
		return fail(err)
	}
	sshDone := make(chan struct{})
	go func() { ssh.Wait(); close(sshDone) }()
	c, err := sftp.NewClientPipe(sr, sw, sftp.UseConcurrentReads(true), sftp.UseConcurrentWrites(true))
	if err != nil {
		return fail(fmt.Errorf("sftp to the machine: %w", err))
	}
	fsys, err := nfsserve.NewSFTPFS(c, remote, uint32(os.Getuid()), uint32(os.Getgid()))
	if err != nil {
		return fail(err)
	}
	srv, err := nfsserve.Start(fsys, uint32(os.Getuid()))
	if err != nil {
		return fail(err)
	}
	defer srv.Close()
	opts := fmt.Sprintf("vers=3,tcp,port=%d,mountport=%d,%s", srv.Port, srv.Port, nfsMountOptions)
	from := "127.0.0.1:" + srv.Export
	if b, err := exec.Command("/sbin/mount_nfs", "-o", opts, from, dir).CombinedOutput(); err != nil {
		return fail(fmt.Errorf("mount_nfs: %s", firstLine(string(b), err)))
	}
	fmt.Fprintln(out, "ready")
	// From now on nobody reads what it says: the pipe goes.
	null, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	syscall.Dup2(int(null.Fd()), 1)
	syscall.Dup2(int(null.Fd()), 2)
	ssh.Stderr = io.Discard

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if f, ok := nfsFrom(dir); !ok || f != from {
				return nil // unmounted (mounts close, umount)
			}
		case <-sshDone:
			// The machine went: a soft mount would only give errors now.
			exec.Command("/sbin/umount", "-f", dir).Run()
			return errors.New("the machine went")
		case <-sig:
			exec.Command("/sbin/umount", "-f", dir).Run()
			return nil
		case <-ctx.Done():
			exec.Command("/sbin/umount", "-f", dir).Run()
			return nil
		}
	}
}

// firstLine is the first non-empty line of s, else err's text.
func firstLine(s string, err error) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return err.Error()
}
