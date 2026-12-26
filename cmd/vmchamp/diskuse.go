package main

import (
	"context"
	"maps"
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// machineDisks is what the own disks of ms take (engine.DiskSizer), asked
// once per backend and engine, in parallel: a vm's overlay header, one
// engine list per container engine. Missing: the backend cannot tell.
func machineDisks(ctx context.Context, ms []engine.Machine) map[string]engine.Disk {
	names := map[string][]string{}
	sizers := map[string]engine.DiskSizer{}
	for _, m := range ms {
		d, ok := engine.BackendOf(&m).(engine.DiskSizer)
		if !ok {
			continue
		}
		k := m.Backend + " " + m.Engine.Host
		names[k] = append(names[k], m.Name)
		sizers[k] = d
	}
	out := map[string]engine.Disk{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for k, ns := range names {
		wg.Go(func() {
			got := sizers[k].DiskSizes(ctx, ns)
			mu.Lock()
			maps.Copy(out, got)
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// statusDisk is what status found on the host for a machine: its own
// disk and its home.
type statusDisk struct {
	disk    engine.Disk
	hasDisk bool
	home    int64
	hasHome bool
}

// diskOf measures m's own disk and the project home at homeDir ("": none)
// in parallel; the home walk is bounded by homeUsage.
func diskOf(ctx context.Context, m engine.Machine, homeDir string) statusDisk {
	var sd statusDisk
	var wg sync.WaitGroup
	if homeDir != "" {
		wg.Go(func() {
			n, err := homeUsage(ctx, homeDir)
			sd.home, sd.hasHome = n, err == nil
		})
	}
	sd.disk, sd.hasDisk = machineDisks(ctx, []engine.Machine{m})[m.Name]
	wg.Wait()
	return sd
}

// line is status's disk line: "1.2 GiB of 30.0 GiB · home 840 MiB" for a
// vm, "120 MiB · home 840 MiB" for a container; "" when nothing is known.
func (sd statusDisk) line() string {
	s := ""
	switch {
	case sd.hasDisk && sd.disk.Size > 0:
		s = diskText(sd.disk.Used, sd.disk.Size, " of ")
	case sd.hasDisk:
		s = ui.Bytes(sd.disk.Used)
	}
	if !sd.hasHome {
		return s
	}
	if s == "" {
		return "home " + ui.Bytes(sd.home)
	}
	return s + ui.Aside("home "+ui.Bytes(sd.home))
}

// diskState is unattended status's disk: each part only if measured.
type diskState struct {
	Used *int64 `json:"used_bytes,omitempty"` // its own disk: a vm's overlay, a container's writable layer
	Size int64  `json:"size_bytes,omitempty"` // a vm disk's virtual size
	Home *int64 `json:"home_bytes,omitempty"` // the project home on the host
}

func (sd statusDisk) state() *diskState {
	if !sd.hasDisk && !sd.hasHome {
		return nil
	}
	var st diskState
	if sd.hasDisk {
		st.Used, st.Size = &sd.disk.Used, sd.disk.Size
	}
	if sd.hasHome {
		st.Home = &sd.home
	}
	return &st
}
