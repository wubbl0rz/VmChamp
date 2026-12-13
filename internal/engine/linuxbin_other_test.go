//go:build !linux

package engine

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// gzELF is a gzipped ELF header for machine m, with tail after it.
func gzELF(t *testing.T, m elf.Machine, tail string) []byte {
	t.Helper()
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(m), Version: uint32(elf.EV_CURRENT), Ehsize: 64}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if err := binary.Write(w, binary.LittleEndian, h); err != nil {
		t.Fatal(err)
	}
	w.Write([]byte(tail))
	w.Close()
	return b.Bytes()
}

func TestUnpackLinuxBin(t *testing.T) {
	here, other := elf.EM_AARCH64, elf.EM_X86_64
	if runtime.GOARCH == "amd64" {
		here, other = other, here
	}
	root := filepath.Join(t.TempDir(), "linuxbin")
	one, err := unpackLinuxBin(root, gzELF(t, here, "one"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(one); !bytes.HasSuffix(b, []byte("one")) {
		t.Errorf("unpacked %q", b)
	}
	if fi, _ := os.Stat(one); fi.Mode().Perm() != 0o500 {
		t.Errorf("mode %v", fi.Mode())
	}
	if again, err := unpackLinuxBin(root, gzELF(t, here, "one")); err != nil || again != one {
		t.Errorf("again: %s %v", again, err)
	}

	// Another build: the first stays while in use, and goes later.
	if _, err := unpackLinuxBin(root, gzELF(t, here, "two")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(one); err != nil {
		t.Errorf("removed while in use: %v", err)
	}
	old := time.Now().Add(-2 * linuxBinKeep)
	os.Chtimes(one, old, old)
	if _, err := unpackLinuxBin(root, gzELF(t, here, "three")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Errorf("an unused one kept: %v", err)
	}

	// Refused, and nothing left behind.
	before, _ := os.ReadDir(root)
	if _, err := unpackLinuxBin(root, gzELF(t, other, "")); err == nil || !strings.Contains(err.Error(), "not EM_") {
		t.Errorf("another architecture: %v", err)
	}
	cut := gzELF(t, here, strings.Repeat("x", 100))
	if _, err := unpackLinuxBin(root, cut[:len(cut)-6]); err == nil {
		t.Error("a cut archive unpacked")
	}
	if after, _ := os.ReadDir(root); len(after) != len(before) {
		t.Errorf("leftovers: %v", after)
	}
}

func TestNoLinuxBin(t *testing.T) {
	defer func(b []byte) { linuxBin = b }(linuxBin)
	linuxBin = nil
	if _, err := initBinary(); !errors.Is(err, errNoLinuxBin) {
		t.Errorf("%v", err)
	}
}
