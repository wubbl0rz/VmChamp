package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// signalsEnv makes TestMain run awaitSignal with the path it names ("tap:": awaitTap).
const signalsEnv = "VMCHAMP_TEST_SIGNALS"

// awaitSignal acts as a command under commandContext: after cancel it
// writes "cleaned up" to path, then hangs until a second signal.
func awaitSignal(path string) {
	if path == "tap:" {
		awaitTap()
	}
	ctx, cancel := commandContext()
	defer cancel()
	fmt.Println("ready")
	<-ctx.Done()
	os.WriteFile(path, []byte("cleaned up"), 0o644)
	fmt.Println("cleaned up")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// SIGTERM or SIGHUP cleans up as Ctrl+C does (build containers were left
// behind); a second one kills at once.
func TestCommandContextSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cleaned")
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), signalsEnv+"="+path)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			lines := bufio.NewScanner(out)
			if !lines.Scan() || lines.Text() != "ready" {
				t.Fatalf("not ready: %q", lines.Text())
			}
			cmd.Process.Signal(sig)
			if !lines.Scan() || lines.Text() != "cleaned up" {
				t.Fatalf("no cleanup after %v: %q", sig, lines.Text())
			}
			if b, _ := os.ReadFile(path); string(b) != "cleaned up" {
				t.Errorf("cleanup: %q", b)
			}
			cmd.Process.Signal(sig)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != sig {
					t.Errorf("second %v: %v", sig, err)
				}
			case <-time.After(10 * time.Second):
				t.Errorf("a second %v did not end it", sig)
			}
		})
	}
}

// awaitTap mirrors runTap's signal setup, blocked reading stdin.
func awaitTap() {
	_, cancel := commandContext()
	defer cancel()
	defaultSignals()
	fmt.Println("ready")
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// The tap client ends at the first SIGTERM despite blocking on stdin;
// else every container reboot waits out systemd's 90 s stop timeout.
func TestTapSignals(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), signalsEnv+"=tap:")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "ready" {
		t.Fatalf("not ready: %q", lines.Text())
	}
	cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
			t.Errorf("SIGTERM: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("SIGTERM did not end the tap client")
	}
}
