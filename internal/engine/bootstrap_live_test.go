//go:build bootstraplive

// Live check of the bootstrap artifacts: pulls debian:trixie-slim, downloads
// the pinned Debian cloud kernel and builds an initramfs, no VM boot. Needs
// network; VMCHAMP_LIVE_DIR is the download dir (default: a temp dir):
//
//	VMCHAMP_LIVE_DIR=/tmp/x go test -tags bootstraplive -count=1 -v -run TestLiveInitramfs ./internal/engine/
package engine

import (
	"archive/tar"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const (
	liveKernelURL = "https://snapshot.debian.org/archive/debian-security/20261122T200302Z/pool/updates/main/l/linux-signed-amd64/linux-image-6.12.118+deb13-cloud-amd64_6.12.118-1_amd64.deb"
	liveKernelSum = "07f23ba1de88377d700e1e2f5b2ee495ff89b0d0bb73fdbd3eac8f6b27609b9a"
)

var liveModules = []string{"virtio_pci", "virtio_blk", "virtio_net", "net_failover", "failover", "ext4", "jbd2", "mbcache", "crc16", "crc32c"}

func TestLiveInitramfs(t *testing.T) {
	dir := os.Getenv("VMCHAMP_LIVE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	ctx := context.Background()

	img, err := PullImage(ctx, "debian:trixie-slim", filepath.Join(dir, "oci"))
	if err != nil {
		t.Fatal(err)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("env %q", cf.Config.Env)
	rc := Flatten(img)
	tr := tar.NewReader(rc)
	var n, size int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		n++
		size += h.Size
	}
	rc.Close()
	t.Logf("rootfs: %d entries, %d MB of file data", n, size>>20)

	deb, err := DownloadPinned(ctx, liveKernelURL, liveKernelSum, dir)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ExtractKernel(deb, dir, liveModules)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(k.Vmlinuz)
	t.Logf("kernel %s, vmlinuz %d KB, modules in %s:", k.Version, fi.Size()>>10, k.ModuleDir)
	for _, m := range k.Modules {
		t.Logf("  %s %s %d KB", m.Name, m.Path, len(m.Data)>>10)
	}

	f, err := os.Create(filepath.Join(dir, "initramfs.cpio"))
	if err != nil {
		t.Fatal(err)
	}
	c := NewCpioWriter(f)
	if err := c.AddTarExcept(func() (io.ReadCloser, error) { return Flatten(img), nil }, nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range k.Modules {
		if err := c.AddFile(k.ModuleDir+"/"+m.Path, 0o644, m.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AddFile("init", 0o755, []byte("#!/bin/sh\necho dummy init\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fi, _ = os.Stat(f.Name())
	t.Logf("%s: %d MB (%d bytes)", f.Name(), fi.Size()>>20, fi.Size())
}
