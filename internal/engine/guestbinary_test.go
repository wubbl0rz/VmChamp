package engine

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

// fakeELF is a minimal static ELF binary (no program headers) for m.
func fakeELF(t *testing.T, m elf.Machine) []byte {
	t.Helper()
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(m), Version: 1, Ehsize: 64, Phentsize: 56, Shentsize: 64}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), 1
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h)
	return b.Bytes()
}

func xzOf(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := xz.NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(b)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func fakeGuestOS(t *testing.T, goos string, bins map[string][]byte) {
	oldOS, oldBins := guestBinOS, guestBinaries
	guestBinOS, guestBinaries = goos, bins
	t.Cleanup(func() { guestBinOS, guestBinaries = oldOS, oldBins })
}

// On Linux the guest binary of the host's arch is this very binary: its
// hash, and so every boot volume and guest binary dir, stays what it was.
func TestGuestBinarySelfOnLinux(t *testing.T) {
	fakeGuestOS(t, "linux", map[string][]byte{})
	exe := filepath.Join(t.TempDir(), "vmchamp")
	os.WriteFile(exe, fakeELF(t, elfMachine[runtime.GOARCH]), 0o755)
	old := helperExe
	helperExe = func() (string, error) { return exe, nil }
	t.Cleanup(func() { helperExe = old })
	if p, err := GuestBinary(runtime.GOARCH); err != nil || p != exe {
		t.Fatalf("%q %v", p, err)
	}
	other := map[string]string{"amd64": "arm64", "arm64": "amd64"}[runtime.GOARCH]
	if _, err := GuestBinary(other); err == nil || !strings.Contains(err.Error(), "no linux/"+other+" build") {
		t.Errorf("another arch without an embedded build: %v", err)
	}
}

// Elsewhere (a Mac) the embedded build is unpacked into the cache once, by
// hash, and must be a linux ELF of the asked arch.
func TestGuestBinaryEmbedded(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	arm := fakeELF(t, elf.EM_AARCH64)
	fakeGuestOS(t, "darwin", map[string][]byte{"arm64": xzOf(t, arm), "amd64": xzOf(t, arm)})
	p, err := GuestBinary("arm64")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, arm) {
		t.Error("unpacked binary differs")
	}
	fi, _ := os.Stat(p)
	if p2, err := GuestBinary("arm64"); err != nil || p2 != p {
		t.Fatalf("again: %q %v", p2, err)
	}
	if fi2, _ := os.Stat(p); !os.SameFile(fi, fi2) {
		t.Error("unpacked again")
	}
	if _, err := GuestBinary("amd64"); err == nil || !strings.Contains(err.Error(), "not amd64") {
		t.Errorf("an arm64 build as amd64: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(filepath.Dir(p))); len(entries) != 1 {
		t.Errorf("left in the cache: %v", entries)
	}
	if _, err := GuestBinary("riscv64"); err == nil {
		t.Error("riscv64 found")
	}
}

func TestGoArch(t *testing.T) {
	for in, want := range map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64", "amd64": "amd64", "s390x": "", "": ""} {
		if g := goArch(in); g != want {
			t.Errorf("goArch(%q) = %q", in, g)
		}
	}
}
