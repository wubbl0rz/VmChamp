package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBz is a bzImage's start with the release, and body behind it.
func fakeBz(release, body string) []byte {
	b := make([]byte, 5*512, 8192)
	b[bzSetupSects] = 4
	copy(b[bzMagicAt:], "HdrS")
	binary.LittleEndian.PutUint16(b[bzProtocolAt:], 0x20f)
	b[bzLoadFlags] = 1
	binary.LittleEndian.PutUint16(b[bzVersionAt:], 0x200)
	copy(b[0x400:], release+" (me@here) #1 SMP\x00")
	return append(b, body...)
}

func fakeImage(release string) []byte {
	b := make([]byte, 256)
	copy(b[arm64ImageMagicAt:], arm64ImageMagic)
	return append(b, "Linux version %s (%s)\x00Linux version "+release+" (me@here)\x00"...)
}

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func guestKernelFor(release string, made int64, kernel, initrd []byte) guestKernel {
	return guestKernel{release, made, int64(len(kernel)), int64(len(initrd)), hexSum(kernel), hexSum(initrd)}
}

func sendAll(parts ...[]byte) func(context.Context, io.Writer) error {
	return func(_ context.Context, w io.Writer) error {
		_, err := w.Write(bytes.Join(parts, nil))
		return err
	}
}

func TestParseGuestKernel(t *testing.T) {
	sum := strings.Repeat("a", 64)
	g, err := parseGuestKernel("1 6.12.123+deb13-amd64 1798000000 12 " + sum + " 34 " + sum)
	if err != nil || g != (guestKernel{"6.12.123+deb13-amd64", 1798000000, 12, 34, sum, sum}) {
		t.Fatalf("%+v %v", g, err)
	}
	for _, l := range []string{
		"", "1", "2 6.1 1 12 " + sum + " 34 " + sum,
		"1 ../../x 1 12 " + sum + " 34 " + sum,
		"1 6..1 1 12 " + sum + " 34 " + sum,
		"1 6.1\x1b[2J 1 12 " + sum + " 34 " + sum,
		"1 6.1 0 12 " + sum + " 34 " + sum,
		"1 6.1 1 -12 " + sum + " 34 " + sum,
		"1 6.1 1 0 " + sum + " 34 " + sum,
		"1 6.1 1 12 /etc/passwd 34 " + sum,
		"1 6.1 1 12 " + sum + " 34 " + sum + " more",
		fmt.Sprintf("1 6.1 1 %d %s 34 %s", maxGuestKernel+1, sum, sum),
		fmt.Sprintf("1 6.1 1 12 %s %d %s", sum, maxGuestInitrd+1, sum),
	} {
		if _, err := parseGuestKernel(l); err == nil {
			t.Errorf("%q: taken", l)
		}
	}
}

// What a guest sends is taken whole and as it said, or leaves nothing.
func TestReceiveKernel(t *testing.T) {
	const rel = "6.12.2-test"
	kernel, initrd := fakeBz(rel, "code"), []byte("initrd")
	good := guestKernelFor(rel, 7, kernel, initrd)
	zeros := make([]byte, 9000)
	elf := append([]byte("\x7fELF"), zeros...)
	short := fakeBz(rel, "")
	noVersion := fakeBz(rel, "code")
	binary.LittleEndian.PutUint16(noVersion[bzVersionAt:], 0xffff)
	for _, c := range []struct {
		name string
		g    guestKernel
		send func(context.Context, io.Writer) error
		err  string // "" taken
	}{
		{"good", good, sendAll(kernel, initrd), ""},
		{"cut in the kernel", good, sendAll(kernel[:100]), "cut off"},
		{"cut in the initrd", good, sendAll(kernel, initrd[:2]), "cut off"},
		{"connection lost", good, func(_ context.Context, w io.Writer) error { w.Write(kernel); return errors.New("lost") }, "lost"},
		{"more than it said", good, sendAll(kernel, initrd, []byte("x")), "more than it said"},
		{"endless", good, func(ctx context.Context, w io.Writer) error {
			for ctx.Err() == nil {
				if _, err := w.Write(zeros); err != nil {
					return err
				}
			}
			return ctx.Err()
		}, "checksum"},
		{"other bytes", good, sendAll(kernel, []byte("INITRD")), "checksum"},
		{"zeros", guestKernelFor(rel, 7, zeros, initrd), sendAll(zeros, initrd), "no x86 kernel"},
		{"an ELF (PVH, multiboot)", guestKernelFor(rel, 7, elf, initrd), sendAll(elf, initrd), "no x86 kernel"},
		{"setup only", guestKernelFor(rel, 7, short, initrd), sendAll(short, initrd), "cut off in its setup"},
		{"no version", guestKernelFor(rel, 7, noVersion, initrd), sendAll(noVersion, initrd), "does not say"},
		{"another version", guestKernelFor("6.12.3-test", 7, kernel, initrd), sendAll(kernel, initrd), `is "6.12.2-test"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			k, err := receiveKernel(t.Context(), dir, "amd64", c.g, c.send)
			ents, _ := os.ReadDir(dir)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Errorf("error %v, want %q", err, c.err)
				}
				if len(ents) != 0 {
					t.Errorf("left %v", ents)
				}
				_, refused := errors.AsType[refusedKernel](err)
				if want := c.g != good; refused != want {
					t.Errorf("refused for good: %v, want %v", refused, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			kp, ip, ok := k.files(dir)
			if !ok || len(ents) != 1 {
				t.Fatalf("files %v, dir %v", ok, ents)
			}
			if a, _ := os.ReadFile(kp); !bytes.Equal(a, kernel) {
				t.Error("another kernel")
			}
			if b, _ := os.ReadFile(ip); !bytes.Equal(b, initrd) {
				t.Error("another initrd")
			}
		})
	}
}

func TestImageRelease(t *testing.T) {
	img := fakeImage("6.12.2-arm64")
	if r, err := imageRelease(img); err != nil || r != "6.12.2-arm64" {
		t.Errorf("%q %v", r, err)
	}
	for _, magic := range []string{"\x7fELF", "\x27\x05\x19\x56"} {
		b := bytes.Clone(img)
		copy(b, magic)
		if _, err := imageRelease(b); err == nil {
			t.Errorf("%x: taken as an Image", magic)
		}
	}
	if _, err := imageRelease(make([]byte, 512)); err == nil {
		t.Error("zeros taken")
	}
}

// kernelBoots fakes vmBoot: it records what boots and fails those in bad.
func kernelBoots(t *testing.T, dir string, bad func(rel string) error) *[]string {
	t.Helper()
	var got []string
	old := bootVM
	t.Cleanup(func() { bootVM = old })
	bootVM = func(_ context.Context, _ string, s *vmState) error {
		if filepath.Dir(s.kernel) != filepath.Dir(s.initrd) {
			t.Errorf("kernel %s with initrd %s", s.kernel, s.initrd)
		}
		r := kernelRelease(s.kernel, "amd64")
		got = append(got, r)
		os.WriteFile(filepath.Join(dir, vmConsoleFile), []byte("console of "+r), 0o600)
		return bad(r)
	}
	return &got
}

// kernelDir is a machine dir made with 1.0, and 2.0 taken for its next start.
func kernelDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, vmKernelFile), fakeBz("1.0", "code"), 0o600)
	os.WriteFile(filepath.Join(dir, vmInitrdFile), []byte("initrd"), 0o600)
	takeFor(t, dir, "2.0", 1)
	return dir
}

func takeFor(t *testing.T, dir, rel string, made int64) guestKernel {
	t.Helper()
	b, i := fakeBz(rel, "code"), []byte("initrd "+rel)
	g := guestKernelFor(rel, made, b, i)
	n, err := receiveKernel(t.Context(), dir, "amd64", g, sendAll(b, i))
	if err != nil {
		t.Fatal(err)
	}
	k := loadVMKernels(dir)
	k.Next = n
	if err := k.save(dir); err != nil {
		t.Fatal(err)
	}
	return g
}

func kernelDirs(dir string) (n int) {
	ents, _ := filepath.Glob(filepath.Join(dir, vmKernelDir+"*"))
	return len(ents)
}

func TestBootNextKernel(t *testing.T) {
	dir := kernelDir(t)
	got := kernelBoots(t, dir, func(string) error { return nil })
	for range 2 {
		if err := vmBootKernel(t.Context(), io.Discard, dir, &vmState{}); err != nil {
			t.Fatal(err)
		}
	}
	takeFor(t, dir, "3.0", 2)
	if err := vmBootKernel(t.Context(), io.Discard, dir, &vmState{}); err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(*got, " "); s != "2.0 2.0 3.0" {
		t.Errorf("booted %s", s)
	}
	k := loadVMKernels(dir)
	if k.Now == nil || k.Now.Release != "3.0" || k.Next != nil || k.Failed != nil || kernelDirs(dir) != 1 {
		t.Errorf("%+v, %d dirs", k, kernelDirs(dir))
	}
	// A taken kernel whose files are gone: the one it was made with.
	os.RemoveAll(filepath.Join(dir, k.Now.Dir))
	if kernel, _ := k.now(dir); kernelRelease(kernel, "amd64") != "1.0" {
		t.Errorf("falls back to %s", kernel)
	}
}

// A kernel that gets to no login: the same start boots the one that worked,
// and it is not taken again unless it was made anew.
func TestBootFallsBack(t *testing.T) {
	dir := kernelDir(t)
	got := kernelBoots(t, dir, func(r string) error {
		if r == "2.0" {
			return kernelFailure{errors.New("exited while it booted")}
		}
		return nil
	})
	for range 2 {
		if err := vmBootKernel(t.Context(), io.Discard, dir, &vmState{}); err != nil {
			t.Fatal(err)
		}
	}
	if s := strings.Join(*got, " "); s != "2.0 1.0 1.0" {
		t.Errorf("booted %s", s)
	}
	k := loadVMKernels(dir)
	if k.Now != nil || k.Next != nil || k.Failed == nil || k.Failed.Release != "2.0" || kernelDirs(dir) != 0 {
		t.Errorf("%+v, %d dirs", k, kernelDirs(dir))
	}
	if b, _ := os.ReadFile(filepath.Join(dir, vmKernelConsole)); string(b) != "console of 2.0" {
		t.Errorf("its console: %q", b)
	}
	b := fakeBz("2.0", "code")
	g := guestKernelFor("2.0", 1, b, []byte("initrd 2.0"))
	if take, drop := k.wants(dir, "amd64", g); take || drop {
		t.Error("the failed kernel is taken again")
	}
	g.Made = 2
	if take, _ := k.wants(dir, "amd64", g); !take {
		t.Error("made anew, it is not taken")
	}
}

// Out of time alone may be a busy host: one more start, then it is given up.
func TestBootLate(t *testing.T) {
	for _, second := range []error{nil, kernelFailure{lateLogin{errors.New("no login in 2m0s")}}} {
		dir := kernelDir(t)
		n := 0
		got := kernelBoots(t, dir, func(r string) error {
			if r != "2.0" {
				return nil
			}
			if n++; n == 1 {
				return kernelFailure{lateLogin{errors.New("no login in 2m0s")}}
			}
			return second
		})
		for i := range 3 {
			if err := vmBootKernel(t.Context(), io.Discard, dir, &vmState{}); err != nil {
				t.Fatal(err)
			}
			if k := loadVMKernels(dir); i == 0 && (k.Next == nil || !k.Next.Late || k.Failed != nil || kernelDirs(dir) != 1) {
				t.Errorf("after the first: %+v", k)
			}
		}
		k := loadVMKernels(dir)
		want := "2.0 1.0 2.0 2.0"
		if second != nil {
			want = "2.0 1.0 2.0 1.0 1.0"
		}
		if s := strings.Join(*got, " "); s != want || k.Next != nil || (k.Failed != nil) != (second != nil) || (k.Now != nil && k.Now.Late) {
			t.Errorf("booted %s, want %s: %+v", s, want, k)
		}
	}
}

// What is not the kernel's fault keeps it waiting.
func TestBootKeepsNext(t *testing.T) {
	down := kernelFailure{errors.New("no login")}
	ctx, cancel := context.WithCancel(t.Context())
	for _, c := range []struct {
		name string
		ctx  context.Context
		bad  func(string) error
		want string
	}{
		{"both fail", t.Context(), func(string) error { return down }, "2.0 1.0"},
		{"not the kernel", t.Context(), func(string) error { return errors.New("netd") }, "2.0"},
		{"ctrl+c", ctx, func(string) error { cancel(); return down }, "2.0"},
	} {
		dir := kernelDir(t)
		got := kernelBoots(t, dir, c.bad)
		if err := vmBootKernel(c.ctx, io.Discard, dir, &vmState{}); err == nil {
			t.Errorf("%s: no error", c.name)
		}
		if s := strings.Join(*got, " "); s != c.want {
			t.Errorf("%s: booted %s, want %s", c.name, s, c.want)
		}
		k := loadVMKernels(dir)
		if k.Next == nil || k.Failed != nil || (k.Next.Tries != 0) != (c.name == "ctrl+c") {
			t.Errorf("%s: %+v", c.name, k)
		}
	}
}

// Starts cut off again and again: the waiting kernel may hang.
func TestBootCutOff(t *testing.T) {
	dir := kernelDir(t)
	var cancel context.CancelFunc
	got := kernelBoots(t, dir, func(r string) error {
		if r == "2.0" {
			cancel()
			return context.Canceled
		}
		return nil
	})
	for i := range 3 {
		var ctx context.Context
		ctx, cancel = context.WithCancel(t.Context())
		err := vmBootKernel(ctx, io.Discard, dir, &vmState{})
		cancel()
		if (err == nil) != (i == 2) {
			t.Errorf("start %d: %v", i, err)
		}
	}
	if s := strings.Join(*got, " "); s != "2.0 2.0 1.0" {
		t.Errorf("booted %s", s)
	}
	if k := loadVMKernels(dir); k.Next != nil || k.Failed == nil || k.Failed.Refused != "2 starts with it were cut off" {
		t.Errorf("%+v", k)
	}
}

func TestKernelWants(t *testing.T) {
	dir := kernelDir(t)
	k := loadVMKernels(dir)
	of := func(rel string, made int64) guestKernel {
		return guestKernelFor(rel, made, fakeBz(rel, "code"), []byte("i"))
	}
	for _, c := range []struct {
		g          guestKernel
		take, drop bool
	}{
		{of("2.0", 1), false, false}, // waits already
		{of("3.0", 5), true, false},
		{of("1.0", 5), false, true}, // back to the one it runs
	} {
		if take, drop := k.wants(dir, "amd64", c.g); take != c.take || drop != c.drop {
			t.Errorf("%s: %v %v", c.g.Release, take, drop)
		}
	}
	// Leftovers of transfers go with the next save.
	os.MkdirAll(filepath.Join(dir, vmKernelTmp+"x"), 0o700)
	os.MkdirAll(filepath.Join(dir, vmKernelDir+"old"), 0o700)
	if err := k.save(dir); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, vmKernelTmp+"*")); len(left) != 0 || kernelDirs(dir) != 1 {
		t.Errorf("left %v, %d dirs", left, kernelDirs(dir))
	}
	// A path in the record is no dir of ours.
	if _, _, ok := (&vmKernel{Dir: vmKernelDir + "/../.."}).files(dir); ok {
		t.Error("a path as dir")
	}
}

// QEMU unpacks a gzip and a zboot by itself: neither passes as the plain
// Image whose release was checked, whatever it has where an Image has its magic.
func TestImageReleasePacked(t *testing.T) {
	if r, err := imageRelease(fakeImage("6.1")); r != "6.1" || err != nil {
		t.Fatalf("a plain Image: %q %v", r, err)
	}
	for _, magic := range []string{"\x1f\x8b", zbootMagic, "\x7fELF", "\x27\x05\x19\x56"} {
		b := fakeImage("6.1")
		copy(b, magic)
		if r, err := imageRelease(b); err == nil {
			t.Errorf("%q: taken as an Image of %s", magic, r)
		}
	}
}
