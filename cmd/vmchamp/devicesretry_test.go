package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// A sync fails right when the last entry goes (picks 1 → 0): the
// device may still be in the machine, so watchDevices syncs again until
// one works (audit2 USB-10). Before, the failed sync counted as done
// and nothing synced after the last unpick ever again.
func TestWatchDevicesRetriesFailedSync(t *testing.T) {
	p := isolatedProject(t)
	spec := usb.Spec{Vendor: 0x1234, Product: 0x5678}
	dev := usb.Device{Vendor: 0x1234, Product: 0x5678, Bus: 1, Addr: 5, Port: "1-2"}
	var mu sync.Mutex
	specs := []usb.Spec{spec}
	var calls []int // picks per sync
	oldOf, oldScan, oldUsable, oldSync, oldEvery := devicesOf, devicesScan, devicesUsable, devicesSync, devicesEvery
	t.Cleanup(func() {
		devicesOf, devicesScan, devicesUsable, devicesSync, devicesEvery = oldOf, oldScan, oldUsable, oldSync, oldEvery
	})
	devicesEvery = 5 * time.Millisecond
	devicesOf = func(*project.Project) []usb.Spec { mu.Lock(); defer mu.Unlock(); return specs }
	devicesScan = func() ([]usb.Device, error) { return []usb.Device{dev}, nil }
	devicesUsable = func(usb.Device) bool { return true }
	devicesSync = func(_ context.Context, _ engine.Backend, _ string, picks []usb.Match, _, _ int) (engine.USBSync, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, len(picks))
		switch len(calls) {
		case 1:
			specs = nil // the user unpicks it
			return engine.USBSync{Attached: []string{dev.Node()}}, nil
		case 2:
			return engine.USBSync{}, errors.New("helper killed")
		}
		return engine.USBSync{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); watchDevices(ctx, engine.DockerBackend{}, p, func(string, ...any) {}) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 3 || calls[0] != 1 || calls[1] != 0 || calls[2] != 0 {
		t.Fatalf("syncs with %v picks, want 1, 0 (fails), 0 again", calls)
	}
}
