package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// signalsEnv makes the test binary (TestMain) run awaitSignal with the
// path it names.
const signalsEnv = "VMCHAMP_TEST_SIGNALS"

// awaitSignal is a command under commandContext: it says "ready", waits
// for its context to end, writes "cleaned up" to path (as a build
// removes its container) and then hangs in its cleanup, which only a
// second signal ends.
func awaitSignal(path string) {
	ctx, cancel := commandContext()
	defer cancel()
	fmt.Println("ready")
	<-ctx.Done()
	os.WriteFile(path, []byte("cleaned up"), 0o644)
	fmt.Println("cleaned up")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// A command killed with SIGTERM or SIGHUP cleans up as on Ctrl+C (a
// build removes its build container, which was left behind); a second
// such signal ends it at once.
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
