package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// makeAr builds an ar archive; odd-sized members get the padding byte.
func makeAr(members ...[2]string) []byte {
	var b bytes.Buffer
	b.WriteString("!<arch>\n")
	for _, m := range members {
		fmt.Fprintf(&b, "%-16s%-12s%-6s%-6s%-8s%-10d`\n", m[0], "0", "0", "0", "100644", len(m[1]))
		b.WriteString(m[1])
		if len(m[1])%2 == 1 {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

func writeDeb(t *testing.T, dataName string, data []byte) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.deb")
	deb := makeAr([2]string{"debian-binary", "2.0\n"}, [2]string{"control.tar.xz", "odd"}, [2]string{dataName, string(data)})
	if err := os.WriteFile(p, deb, 0o644); err != nil {
		t.Fatal(err)
	}
	return openFile(t, p)
}

// openFile opens p for the rest of the test.
func openFile(t *testing.T, p string) *os.File {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func kernelTar(t *testing.T, withDep bool) []byte {
	ko := func(deps string) string { return string(xzBytes(t, fakeKo(t, "depends="+deps))) }
	es := []tarEntry{
		{h: tar.Header{Name: "./boot/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{h: tar.Header{Name: "./boot/vmlinuz-6.1-cloud", Typeflag: tar.TypeReg, Mode: 0o644}, data: "KERNEL"},
		{h: tar.Header{Name: "./boot/config-6.1-cloud", Typeflag: tar.TypeReg, Mode: 0o644}, data: "CONFIG"},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/kernel/drivers/net/virtio_net.ko.xz", Typeflag: tar.TypeReg, Mode: 0o644}, data: ko("net_failover")},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/kernel/drivers/net/net_failover.ko.xz", Typeflag: tar.TypeReg, Mode: 0o644}, data: ko("failover")},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/kernel/net/core/failover.ko.xz", Typeflag: tar.TypeReg, Mode: 0o644}, data: ko("")},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/kernel/drivers/block/virtio_blk.ko.xz", Typeflag: tar.TypeReg, Mode: 0o644}, data: ko("")},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/kernel/unused.ko.xz", Typeflag: tar.TypeReg, Mode: 0o644}, data: "not xz"},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/modules.builtin", Typeflag: tar.TypeReg, Mode: 0o644}, data: "kernel/fs/ext4/ext4.ko\nkernel/drivers/virtio/virtio_pci.ko\n"},
		{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/modules.builtin.modinfo", Typeflag: tar.TypeReg, Mode: 0o644}, data: "crc32c_generic.alias=crypto-crc32c\x00crc32c_generic.alias=crc32c\x00crc32c_generic.license=GPL\x00"},
	}
	if withDep {
		// modules.dep wins over .modinfo: here virtio_blk "needs" failover.
		es = append(es, tarEntry{h: tar.Header{Name: "./usr/lib/modules/6.1-cloud/modules.dep", Typeflag: tar.TypeReg, Mode: 0o644}, data: "kernel/drivers/net/virtio_net.ko.xz: kernel/drivers/net/net_failover.ko.xz kernel/net/core/failover.ko.xz\n" +
			"kernel/drivers/net/net_failover.ko.xz: kernel/net/core/failover.ko.xz\nkernel/net/core/failover.ko.xz:\nkernel/drivers/block/virtio_blk.ko.xz: kernel/net/core/failover.ko.xz\n"})
	}
	return makeTar(t, es)
}

func TestDebFiles(t *testing.T) {
	t.Parallel()
	tb := kernelTar(t, false)
	for name, data := range map[string][]byte{
		"data.tar":     tb,
		"data.tar.xz":  xzBytes(t, tb),
		"data.tar.zst": zstBytes(t, tb),
	} {
		d, err := DebFiles(writeDeb(t, name, data))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var names []string
		for {
			h, err := d.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			names = append(names, debName(h.Name))
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if len(names) != 10 || names[1] != "boot/vmlinuz-6.1-cloud" {
			t.Errorf("%s: %v", name, names)
		}
	}
	if _, err := DebFiles(writeDeb(t, "data.tar.lz", nil)); err == nil {
		t.Error("unsupported compression: want error")
	}
	p := filepath.Join(t.TempDir(), "bad.deb")
	os.WriteFile(p, []byte("not ar"), 0o644)
	if _, err := DebFiles(openFile(t, p)); err == nil {
		t.Error("not ar: want error")
	}
}

func TestExtractKernel(t *testing.T) {
	t.Parallel()
	for _, withDep := range []bool{false, true} {
		dir := t.TempDir()
		k, err := ExtractKernel(writeDeb(t, "data.tar.xz", xzBytes(t, kernelTar(t, withDep))), dir,
			[]string{"virtio_pci", "virtio_blk", "virtio_net", "ext4", "crc32c"})
		if err != nil {
			t.Fatal(err)
		}
		if k.Version != "6.1-cloud" || k.ModuleDir != "usr/lib/modules/6.1-cloud" || k.Vmlinuz != filepath.Join(dir, "vmlinuz-6.1-cloud") {
			t.Errorf("%+v", k)
		}
		if b, _ := os.ReadFile(k.Vmlinuz); string(b) != "KERNEL" {
			t.Errorf("vmlinuz %q", b)
		}
		var names, paths []string
		for _, m := range k.Modules {
			names = append(names, m.Name)
			paths = append(paths, m.Path)
			if !bytes.HasPrefix(m.Data, []byte("\x7fELF")) {
				t.Errorf("%s: not decompressed", m.Name)
			}
		}
		want := []string{"virtio_blk", "failover", "net_failover", "virtio_net"}
		if withDep {
			want = []string{"failover", "virtio_blk", "net_failover", "virtio_net"}
		}
		if !reflect.DeepEqual(names, want) {
			t.Errorf("withDep %v: %v", withDep, names)
		}
		if paths[len(paths)-1] != "kernel/drivers/net/virtio_net.ko" {
			t.Errorf("paths %v", paths)
		}
	}
	if _, err := ExtractKernel(writeDeb(t, "data.tar", kernelTar(t, false)), t.TempDir(), []string{"nope"}); err == nil {
		t.Error("unknown module: want error")
	}
}

func TestDownloadPinned(t *testing.T) {
	t.Parallel()
	body := "deb contents"
	s := sha256.Sum256([]byte(body))
	sum := hex.EncodeToString(s[:])
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	defer srv.Close()
	ctx := context.Background()
	dir := t.TempDir()

	f, err := DownloadPinned(ctx, srv.URL+"/pool/k.deb", sum, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != body || f.Name() != filepath.Join(dir, "k.deb") {
		t.Fatalf("%s: %q", f.Name(), b)
	}
	f.Close()
	f, err = DownloadPinned(ctx, srv.URL+"/pool/k.deb", sum, dir)
	if err != nil || hits.Load() != 1 {
		t.Fatalf("cached: err %v, hits %d", err, hits.Load())
	}
	// What the caller reads is what was checked, whatever the path
	// holds later.
	os.WriteFile(filepath.Join(dir, "swap"), []byte("evil"), 0o644)
	os.Rename(filepath.Join(dir, "swap"), filepath.Join(dir, "k.deb"))
	if b, _ := io.ReadAll(f); string(b) != body {
		t.Errorf("read %q after the swap", b)
	}
	f.Close()
	// A cached file with another sum is fetched again.
	f, err = DownloadPinned(ctx, srv.URL+"/pool/k.deb", sum, dir)
	if err != nil || hits.Load() != 2 {
		t.Fatalf("bad cache: err %v, hits %d", err, hits.Load())
	}
	if b, _ := io.ReadAll(f); string(b) != body {
		t.Errorf("refetched %q", b)
	}
	f.Close()
	if _, err := DownloadPinned(ctx, srv.URL+"/other.deb", strings.Repeat("0", 64), dir); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("bad sum: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "other.deb")); err == nil {
		t.Error("a file with a bad sum was kept")
	}
	if _, err := DownloadPinned(ctx, srv.URL+"/missing", sum, dir); err == nil {
		t.Error("404: want error")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("leftovers: %v", ents)
	}
}
