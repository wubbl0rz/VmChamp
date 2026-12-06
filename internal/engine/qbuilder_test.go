package engine

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

func TestQBuilderSpec(t *testing.T) {
	img := BuilderImage{Root: "/c/root.raw", Kernel: "/c/vmlinuz", Initrd: "/c/initrd", Rev: "abc"}
	pub := "ssh-ed25519 AAAAC3Nza vmchamp\n"
	old := hostMemMiB
	defer func() { hostMemMiB = old }()
	hostMemMiB = func() int { return 19 << 10 }
	s, err := qbuilderSpec(img, "/b/root-0123456789abcdef.qcow2", pub, "/c/data.raw", "/r", "/c/console.log")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkSpec(s); err != nil {
		t.Fatal(err)
	}
	if s.Name != QBuilderName || s.MemMiB != 4096 || s.CPUs < 1 || s.CPUs > 8 || s.NetSocket != "/r/net.sock" || s.Vsock || len(s.Shares) != 0 {
		t.Errorf("spec %+v", s)
	}
	key := base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(pub)))
	for _, w := range []string{"root=/dev/vda rw ", "console=ttyS0", "vmchamp.key=" + key, "vmchamp.host=vmchamp-builder"} {
		if !strings.Contains(s.Cmdline, w) {
			t.Errorf("cmdline %q: no %q", s.Cmdline, w)
		}
	}
	a := strings.Join(qemuArgs(s, "GenuineIntel"), " ")
	for _, w := range []string{
		"-m 4096M",
		"-kernel /c/vmlinuz -initrd /c/initrd",
		// The root: the boot's throwaway overlay, never the image's
		// root.raw (VM-F6).
		"-drive file=/b/root-0123456789abcdef.qcow2,format=qcow2,if=none,id=disk0,cache=unsafe,aio=threads,discard=unmap,detect-zeroes=unmap -device virtio-blk-pci,drive=disk0,disable-legacy=on,serial=vmchamp-root",
		"-drive file=/c/data.raw,format=raw,if=none,id=disk1,cache=writeback,aio=threads,discard=unmap,detect-zeroes=unmap -device virtio-blk-pci,drive=disk1,disable-legacy=on,serial=vmchamp-data",
		"-netdev stream,id=net0,server=off,addr.type=unix,addr.path=/r/net.sock",
		"-chardev socket,id=console,path=/r/console.sock -serial chardev:console",
		"-cpu host,vmx=off",
	} {
		if !strings.Contains(a, w) {
			t.Errorf("argv lacks %q:\n%s", w, a)
		}
	}
	if strings.Contains(a, "root.raw") {
		t.Errorf("the image's root on the argv: %s", a)
	}
	if strings.Contains(a, "readonly") {
		t.Errorf("a read-only disk: %s", a)
	}
}

func TestQBuilderMem(t *testing.T) {
	old := hostMemMiB
	defer func() { hostMemMiB = old }()
	for host, want := range map[int]int{0: 2048, 4096: 2048, 12 << 10: 3072, 19 << 10: 4096, 64 << 10: 4096} {
		hostMemMiB = func() int { return host }
		if got := qbuilderMem(); got != want {
			t.Errorf("host %d MiB: %d, want %d", host, got, want)
		}
	}
}

func TestQBuilderNetdArgs(t *testing.T) {
	w, _ := netd.ParseNetwork("10.0.3.0/24")
	got := strings.Join(qbuilderNetdArgs("/r", "/c", w), " ")
	if want := "internal netd --socket /r/net.sock --network 10.0.3.0/24 --mode internet --forward /r/ssh.sock=10.0.3.15:22 --log /c/netd.log"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestEnsureData(t *testing.T) {
	p := filepath.Join(t.TempDir(), "data.raw")
	if err := ensureData(p); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Size() != 64<<30 {
		t.Errorf("size %d", fi.Size())
	}
	if blocks := diskUsage(filepath.Dir(p)); blocks > 1<<20 {
		t.Errorf("not sparse: %d bytes", blocks)
	}
	os.WriteFile(p, []byte("kept"), 0o600)
	if err := ensureData(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "kept" {
		t.Error("an existing data disk was replaced")
	}
}

// The builder's transport: docker.sock on the host, a streamlocal channel
// to dockerd's socket in the builder per connection.
func TestQBuilderDocker(t *testing.T) {
	dir := t.TempDir()
	remote := filepath.Join(dir, "docker.sock")
	rl, err := net.Listen("unix", remote)
	if err != nil {
		t.Fatal(err)
	}
	pings := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			pings++
			w.Write([]byte("OK"))
			return
		}
		http.NotFound(w, r)
	})}
	go srv.Serve(rl)
	defer srv.Close()

	f := newFakeSSHD(t)
	b := &QBuilder{ssh: f.target(), sock: filepath.Join(dir, "host", "docker.sock"), log: io.Discard}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.serveDocker(ctx, remote); err != nil {
		t.Fatal(err)
	}
	if err := b.Client().PingWithContext(ctx); err != nil {
		t.Fatal(err)
	}
	if pings != 2 || f.logins.Load() != 1 {
		t.Errorf("%d pings, %d logins", pings, f.logins.Load())
	}
	b.Stop()
	if _, err := os.Stat(b.Socket()); !os.IsNotExist(err) {
		t.Errorf("socket left after Stop: %v", err)
	}

	// No dockerd: it says so.
	b = &QBuilder{ssh: f.target(), sock: filepath.Join(dir, "host2", "docker.sock"), log: io.Discard}
	defer b.Stop()
	ctx, cancel = context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := b.serveDocker(ctx, filepath.Join(dir, "none.sock")); err == nil {
		t.Error("no dockerd, no error")
	}
}
