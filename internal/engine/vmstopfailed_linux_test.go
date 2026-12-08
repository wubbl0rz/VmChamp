package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// guestInBootQMP serves QMP on dir's qmp.sock, any number of
// connections, as qemu does with a guest in its boot: the power button
// is taken but the guest never powers off; quit ends qemu (quit). It
// returns the commands it got.
func guestInBootQMP(t *testing.T, dir string, quit func()) func() []string {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(dir, qmpSockFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var cmds []string
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				w := json.NewEncoder(c)
				w.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}, "capabilities": []string{}}})
				r := bufio.NewScanner(c)
				for r.Scan() {
					var req struct {
						Execute string `json:"execute"`
						ID      any    `json:"id"`
					}
					json.Unmarshal(r.Bytes(), &req)
					if req.Execute != "qmp_capabilities" {
						mu.Lock()
						cmds = append(cmds, req.Execute)
						mu.Unlock()
					}
					w.Encode(map[string]any{"return": map[string]any{}, "id": req.ID})
					if req.Execute == "quit" {
						quit()
						return
					}
				}
			}()
		}
	}()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), cmds...)
	}
}

// After Ctrl+C (ctx ended) a boot that failed stops its qemu at once:
// no power button the guest in its boot does not answer, which kept
// vmchamp start hanging for 10 s in "creating the machine".
func TestVMStopFailedBootCancelled(t *testing.T) {
	dir := t.TempDir()
	q := fakeHelper(t, dir, qemuBin, qemuPidFile)
	cmds := guestInBootQMP(t, dir, func() { q.Process.Kill() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Now()
	vmStopFailedBoot(ctx, dir)
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("stopping after Ctrl+C took %v", d)
	}
	if _, ok := vmAlive(dir); ok {
		t.Error("qemu alive after the stop")
	}
	for _, c := range cmds() {
		if c == "system_powerdown" {
			t.Errorf("pressed the power button after Ctrl+C: %v", cmds())
			break
		}
	}
}

// Without Ctrl+C a boot that failed gives its guest the power button
// first.
func TestVMStopFailedBootPowerdown(t *testing.T) {
	dir := t.TempDir()
	q := fakeHelper(t, dir, qemuBin, qemuPidFile)
	cmds := guestInBootQMP(t, dir, func() { q.Process.Kill() })
	ctx := context.Background()
	done := make(chan struct{})
	go func() {
		vmStopFailedBoot(ctx, dir)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c := cmds(); len(c) > 0 {
			if c[0] != "system_powerdown" {
				t.Errorf("first command %q, want system_powerdown", c[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no QMP command")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Ended by hand: the full wait is vmFailedBootStop.
	q.Process.Kill()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("no end after qemu ended")
	}
}
