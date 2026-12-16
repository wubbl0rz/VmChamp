package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestVMHostOK(t *testing.T) {
	h := VMHost{QEMU: "/q", QEMUVersion: "10.0", Virtiofsd: "/v", Accel: true}
	if !h.OK() {
		t.Errorf("%+v not OK", h)
	}
	for _, f := range []func(*VMHost){
		func(h *VMHost) { h.QEMU = "" },
		func(h *VMHost) { h.Virtiofsd = "" },
		func(h *VMHost) { h.Accel = false },
	} {
		c := h
		f(&c)
		if c.OK() {
			t.Errorf("%+v OK", c)
		}
	}
	if !vmReady && CanQEMU() {
		t.Error("CanQEMU without vmReady")
	}
}

func TestPingCovers(t *testing.T) {
	for _, tc := range []struct {
		r    string
		gids []int
		want bool
	}{
		{"0\t2147483647\n", []int{1000}, true},
		{"1\t0\n", []int{0, 1000}, false}, // the kernel's default: nobody
		{"100 200", []int{1000, 150}, true},
		{"100 200", []int{1000}, false},
		{"100 200", []int{100}, true},
		{"100 200", []int{200}, true},
		{"garbage", []int{0}, false},
		{"", []int{0}, false},
	} {
		if got := pingCovers(tc.r, tc.gids); got != tc.want {
			t.Errorf("pingCovers(%q, %v) = %v", tc.r, tc.gids, got)
		}
	}
}

func TestElfInterp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the test binary as an ELF file (vm backend, Linux only so far)")
	}
	f := filepath.Join(t.TempDir(), "f")
	os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755)
	if _, err := elfInterp(f); err == nil {
		t.Error("not ELF: no error")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	if _, err := elfInterp(exe); err != nil {
		t.Errorf("the test binary: %v", err)
	}
}
