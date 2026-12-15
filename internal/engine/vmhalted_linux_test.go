package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// haltedQMP serves QMP on dir's qmp.sock as a qemu whose guest is in the
// state status: on gets each command and may change the state; quit ends
// it. It returns the commands it got.
func haltedQMP(t *testing.T, dir string, status *string, on func(cmd string), quit func()) func() []string {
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
					ret := map[string]any{}
					mu.Lock()
					switch req.Execute {
					case "qmp_capabilities":
					case "query-status":
						ret["status"] = *status
					default:
						cmds = append(cmds, req.Execute)
						if on != nil {
							on(req.Execute)
						}
					}
					mu.Unlock()
					w.Encode(map[string]any{"return": ret, "id": req.ID})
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
		return slices.Clone(cmds)
	}
}

// A guest QEMU paused (the disk of the host was full: io-error) cannot
// answer the power button: stop ends its qemu at once, in whatever state.
func TestVMStopHalted(t *testing.T) {
	for _, st := range []string{"io-error", "paused", "internal-error", "guest-panicked", "shutdown"} {
		t.Run(st, func(t *testing.T) {
			dir := t.TempDir()
			q := fakeHelper(t, dir, qemuBin, qemuPidFile)
			status := st
			cmds := haltedQMP(t, dir, &status, nil, func() { q.Process.Kill() })
			if got := vmRunState(context.Background(), dir); got != st {
				t.Fatalf("state %q, want %q", got, st)
			}
			t0 := time.Now()
			if err := vmStop(context.Background(), dir, 30*time.Second); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(t0); d > 3*time.Second {
				t.Errorf("stop waited %v for a guest that does not run", d)
			}
			if _, ok := vmAlive(dir); ok {
				t.Error("qemu alive after the stop")
			}
			if got := cmds(); !slices.Equal(got, []string{"quit"}) {
				t.Errorf("commands %v, want only quit", got)
			}
		})
	}
}

// A guest that sleeps is woken, then gets the power button.
func TestVMStopSuspended(t *testing.T) {
	dir := t.TempDir()
	q := fakeHelper(t, dir, qemuBin, qemuPidFile)
	status := "suspended"
	cmds := haltedQMP(t, dir, &status, func(cmd string) {
		if cmd == "system_powerdown" {
			q.Process.Kill()
		}
	}, func() { q.Process.Kill() })
	if got := vmRunState(context.Background(), dir); got != "suspended" {
		t.Fatalf("state %q", got)
	}
	if err := vmStop(context.Background(), dir, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := cmds(); len(got) < 2 || got[0] != "system_wakeup" || got[1] != "system_powerdown" {
		t.Errorf("commands %v, want system_wakeup, system_powerdown", got)
	}
}

func TestVMResume(t *testing.T) {
	defer func(a, b time.Duration) { vmResumeSettle, vmWakeWait = a, b }(vmResumeSettle, vmWakeWait)
	vmResumeSettle, vmWakeWait = 150*time.Millisecond, time.Second
	for _, c := range []struct {
		name, state string
		after       map[string]string // the state a command leaves
		want        []string
		halted      string // the HaltedError's state; "": continued
	}{
		{"space again", "io-error", map[string]string{"cont": "running"}, []string{"cont"}, ""},
		{"disk still full", "io-error", map[string]string{"cont": "io-error"}, []string{"cont"}, "io-error"},
		{"paused", "paused", map[string]string{"cont": "running"}, []string{"cont"}, ""},
		{"sleeps", "suspended", map[string]string{"system_wakeup": "running"}, []string{"system_wakeup"}, ""},
		{"crashed", "guest-panicked", nil, nil, "guest-panicked"},
		{"internal error", "internal-error", nil, nil, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			q := fakeHelper(t, dir, qemuBin, qemuPidFile)
			status := c.state
			cmds := haltedQMP(t, dir, &status, func(cmd string) {
				if s, ok := c.after[cmd]; ok {
					status = s
				}
			}, func() { q.Process.Kill() })
			err := vmResume(context.Background(), "vmchamp-x", dir, c.state)
			var he *HaltedError
			switch {
			case c.halted == "" && err != nil:
				t.Fatalf("not continued: %v", err)
			case c.halted != "" && (!errors.As(err, &he) || he.State != c.halted):
				t.Fatalf("error %v, want a HaltedError in %s", err, c.halted)
			}
			if got := cmds(); !slices.Equal(got, c.want) {
				t.Errorf("commands %v, want %v", got, c.want)
			}
			if _, ok := vmAlive(dir); !ok {
				t.Error("qemu ended")
			}
		})
	}
}

func TestMachineAlive(t *testing.T) {
	for _, c := range []struct {
		backend, state                    string
		alive, running, halted, resumable bool
	}{
		{BackendVM, "running", true, true, false, false},
		{BackendVM, "stopped", false, false, false, false},
		{BackendVM, "io-error", true, false, true, true},
		{BackendVM, "paused", true, false, true, true},
		{BackendVM, "suspended", true, false, true, true},
		{BackendVM, "internal-error", true, false, true, false},
		{BackendVM, "guest-panicked", true, false, true, false},
		{BackendContainer, "paused", true, false, true, true},
		{BackendContainer, "restarting", true, false, true, false},
		{BackendContainer, "exited", false, false, false, false},
		{BackendContainer, "", false, false, false, false},
	} {
		m := &Machine{Backend: c.backend, State: c.state}
		if m.Alive() != c.alive || m.Running() != c.running || m.Halted() != c.halted || m.Resumable() != c.resumable {
			t.Errorf("%s %q: alive %v running %v halted %v resumable %v", c.backend, c.state, m.Alive(), m.Running(), m.Halted(), m.Resumable())
		}
	}
	for _, s := range []string{"created", "exited", "dead"} {
		if containerState(s) != "stopped" {
			t.Errorf("containerState(%q) = %q", s, containerState(s))
		}
	}
}
