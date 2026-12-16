package engine

import (
	"bytes"
	"compress/gzip"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(b)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func zst(t *testing.T, b []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	return w.EncodeAll(b, nil)
}

// zboot is an EFI zboot file around payload, with more after it.
func zboot(typ string, payload []byte) []byte {
	h := make([]byte, 0x80)
	copy(h, zbootMagic)
	binary.LittleEndian.PutUint32(h[zbootPayloadAt:], uint32(len(h)))
	binary.LittleEndian.PutUint32(h[zbootPayloadAt+4:], uint32(len(payload)))
	copy(h[zbootTypeAt:], typ)
	return append(append(h, payload...), "\x00\x10\x00\x00the rest"...)
}

// efiStub is a PE file with data in section name, padded as a linker does.
func efiStub(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	padded := append(bytes.Clone(data), make([]byte, 512-len(data)%512)...)
	b := make([]byte, 0x40)
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[0x3c:], 0x40)
	out := bytes.NewBuffer(append(b, "PE\x00\x00"...))
	sec := pe.SectionHeader32{VirtualSize: uint32(len(data)), SizeOfRawData: uint32(len(padded)), PointerToRawData: 0x200}
	copy(sec.Name[:], name)
	for _, v := range []any{pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_ARM64, NumberOfSections: 1}, sec} {
		if err := binary.Write(out, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	out.Write(make([]byte, 0x200-out.Len()))
	out.Write(padded)
	return out.Bytes()
}

// Every packing the distros use gives the plain Image; what is none, damaged
// or too big is an error, never half a kernel.
func TestARM64Image(t *testing.T) {
	image := bytes.Repeat([]byte("kernel "), 4000)
	copy(image, "MZ\x40\xfa")
	copy(image[arm64ImageMagicAt:], arm64ImageMagic)
	for name, b := range map[string][]byte{
		"plain (Debian)":               image,
		"gzip (Ubuntu 24.04)":          gz(t, image),
		"zboot gzip (EL)":              zboot("gzip", gz(t, image)),
		"zboot zstd (Fedora)":          zboot("zstd", zst(t, image)),
		"stub of zboot (Ubuntu 26.04)": efiStub(t, ".linux", zboot("zstd", zst(t, image))),
		"stub of the plain Image":      efiStub(t, ".linux", image),
	} {
		if got, err := arm64Image(b); err != nil || !bytes.Equal(got, image) {
			t.Errorf("%s: %d bytes of %d, %v", name, len(got), len(image), err)
		}
	}

	z := zboot("zstd", zst(t, image))
	long := bytes.Clone(z)
	binary.LittleEndian.PutUint32(long[zbootPayloadAt+4:], 1<<31)
	half := gz(t, image)
	nested := image
	for range 5 {
		nested = gz(t, nested)
	}
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"empty":            {nil, "no arm64 kernel"},
		"an x86 bzImage":   {append([]byte("\xea\x05\x00\xc0"), image[4:56]...), "no arm64 kernel"},
		"zboot's header":   {z[:40], "cut off"},
		"zboot's payload":  {long, "cut off"},
		"zboot lz4":        {zboot("lz4", image), `"lz4"`},
		"a cut gzip":       {half[:len(half)/2], "gzip"},
		"a stub of none":   {efiStub(t, ".text", image), "no section .linux"},
		"packed and again": {nested, "too many times"},
		"too big":          {gz(t, make([]byte, kernelImageMax+1)), "MiB unpacked"},
		"too big, zstd":    {zboot("zstd", zst(t, make([]byte, kernelImageMax+1))), "MiB unpacked"},
	} {
		if got, err := arm64Image(c.b); err == nil || got != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %d bytes, %v, want an error with %q", name, len(got), err, c.want)
		}
	}
}

// A base's kernel file is unpacked once; libkrun gets nothing but that.
func TestUnpackArm64Kernel(t *testing.T) {
	image := bytes.Repeat([]byte("kernel "), 4000)
	copy(image, "MZ\x40\xfa")
	copy(image[arm64ImageMagicAt:], arm64ImageMagic)
	p := filepath.Join(t.TempDir(), "vmlinuz")
	for name, b := range map[string][]byte{"plain": image, "packed": gz(t, image)} {
		os.WriteFile(p, b, 0o644)
		if err := plainKernel(p); (err == nil) != (name == "plain") {
			t.Errorf("%s: plainKernel %v", name, err)
		}
		if err := unpackArm64Kernel(p); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, image) || plainKernel(p) != nil {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
	os.WriteFile(p, []byte("none"), 0o644)
	if err := unpackArm64Kernel(p); err == nil {
		t.Error("no kernel: no error")
	}
	if err := plainKernel(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Errorf("no kernel: %v", err)
	}
}
