package engine

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// FuzzParseGuestKernel: the machine's line about its kernel reads into sizes
// within the bounds and a release that is safe in a path and on a terminal.
func FuzzParseGuestKernel(f *testing.F) {
	sum := strings.Repeat("a", 64)
	f.Add("1 6.12.123+deb13-amd64 1798000000 12 " + sum + " 34 " + sum)
	f.Add("1 6..1 1 12 " + sum + " 34 " + sum)
	f.Add("1 6.1 +1 0x12 " + sum + " 9223372036854775808 " + sum)
	f.Fuzz(func(t *testing.T, line string) {
		g, err := parseGuestKernel(line)
		if err != nil {
			return
		}
		if g.KernelSize < 1 || g.KernelSize > maxGuestKernel || g.InitrdSize < 1 || g.InitrdSize > maxGuestInitrd || g.Made < 1 {
			t.Fatalf("%q: %+v", line, g)
		}
		if len(g.KernelSum) != 64 || len(g.InitrdSum) != 64 || strings.Contains(g.Release, "..") || strings.ContainsFunc(g.Release+g.KernelSum+g.InitrdSum, func(r rune) bool { return r <= ' ' || r > '~' || r == '/' }) {
			t.Fatalf("%q: %+v", line, g)
		}
	})
}

// FuzzKernelRelease: a kernel's header, of both archs, reads or fails, and
// what passes as a bzImage is none of the formats QEMU tries besides.
func FuzzKernelRelease(f *testing.F) {
	f.Add(fakeBz("6.1", "code"), int64(9000))
	f.Add(fakeImage("6.1"), int64(300))
	f.Fuzz(func(t *testing.T, b []byte, size int64) {
		if _, err := bzRelease(b[:min(len(b), bzSetupMax)], size); err == nil && string(b[0x202:0x206]) != "HdrS" {
			t.Fatal("taken without the boot protocol's magic")
		}
		if r, err := imageRelease(b); err == nil {
			if !releaseRE.MatchString(r) {
				t.Fatalf("release %q", r)
			}
			if packed(b) {
				t.Fatalf("taken as a plain Image: %x", b[:4])
			}
		}
	})
}

// packed tells whether QEMU would take b for something else than an Image.
func packed(b []byte) bool {
	for _, m := range []string{"\x7fELF", "\x27\x05\x19\x56", "\x1f\x8b", zbootMagic} {
		if bytes.HasPrefix(b, []byte(m)) {
			return true
		}
	}
	return false
}

// FuzzARM64Image: whatever a machine sends as its arm64 kernel unpacks to an
// Image within the bound, or fails.
func FuzzARM64Image(f *testing.F) {
	img := fakeImage("6.1")
	f.Add(img)
	var gzb bytes.Buffer
	w := gzip.NewWriter(&gzb)
	w.Write(img)
	w.Close()
	f.Add(gzb.Bytes())
	f.Add(zboot("gzip", gzb.Bytes()))
	f.Add(zboot("xz", []byte("\xfd7zXZ\x00")))
	if z, err := zstd.NewWriter(nil); err == nil {
		f.Add(zboot("zstd", z.EncodeAll(img, nil)))
		z.Close()
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		out, err := arm64Image(b)
		if err != nil {
			return
		}
		if len(out) > max(kernelImageMax, len(b)) || string(out[arm64ImageMagicAt:][:4]) != arm64ImageMagic {
			t.Fatalf("%d bytes, no Image", len(out))
		}
	})
}
