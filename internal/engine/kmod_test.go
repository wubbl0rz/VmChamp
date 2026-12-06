package engine

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// fakeKo is a minimal ELF64 relocatable with only a .modinfo section.
func fakeKo(t *testing.T, modinfo ...string) []byte {
	t.Helper()
	info := []byte(strings.Join(modinfo, "\x00") + "\x00")
	shstr := []byte("\x00.modinfo\x00.shstrtab\x00")
	infoOff := uint64(64)
	strOff := infoOff + uint64(len(info))
	shOff := (strOff + uint64(len(shstr)) + 7) &^ 7
	var b bytes.Buffer
	h := elf.Header64{
		Type: uint16(elf.ET_REL), Machine: uint16(elf.EM_X86_64), Version: 1,
		Shoff: shOff, Ehsize: 64, Shentsize: 64, Shnum: 3, Shstrndx: 2,
	}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS64)
	h.Ident[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	h.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(binary.Write(&b, binary.LittleEndian, h))
	b.Write(info)
	b.Write(shstr)
	b.Write(make([]byte, shOff-uint64(b.Len())))
	for _, s := range []elf.Section64{
		{},
		{Name: 1, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_ALLOC), Off: infoOff, Size: uint64(len(info)), Addralign: 1},
		{Name: 10, Type: uint32(elf.SHT_STRTAB), Off: strOff, Size: uint64(len(shstr)), Addralign: 1},
	} {
		must(binary.Write(&b, binary.LittleEndian, s))
	}
	return b.Bytes()
}

func xzBytes(t *testing.T, b []byte) []byte {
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

func zstBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	return w.EncodeAll(b, nil)
}

func TestModName(t *testing.T) {
	for in, want := range map[string]string{
		"kernel/net/core/failover.ko.xz": "failover",
		"virtio-net":                     "virtio_net",
		"kernel/fs/ext4/ext4.ko":         "ext4",
		"crc32c-intel.ko.zst":            "crc32c_intel",
	} {
		if got := ModName(in); got != want {
			t.Errorf("ModName(%q) = %q, want %q", in, got, want)
		}
	}
}

const testModulesDep = `kernel/drivers/net/virtio_net.ko.xz: kernel/drivers/net/net_failover.ko.xz kernel/net/core/failover.ko.xz
kernel/drivers/net/net_failover.ko.xz: kernel/net/core/failover.ko.xz
kernel/net/core/failover.ko.xz:
kernel/drivers/block/virtio_blk.ko.xz:
kernel/fs/ext4/ext4.ko.zst: kernel/fs/jbd2/jbd2.ko.zst kernel/fs/mbcache.ko kernel/lib/crc16.ko.xz
kernel/fs/jbd2/jbd2.ko.zst:
kernel/fs/mbcache.ko:
kernel/lib/crc16.ko.xz:
`

func TestResolveModules(t *testing.T) {
	g, err := ParseModulesDep(strings.NewReader(testModulesDep))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.ParseBuiltin(strings.NewReader("kernel/drivers/virtio/virtio_pci.ko\nkernel/lib/crc16.ko\n")); err != nil {
		t.Fatal(err)
	}
	got, err := g.Resolve([]string{"virtio_pci", "virtio-net", "virtio_blk", "ext4", "failover"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"failover", "net_failover", "virtio_net", "virtio_blk", "jbd2", "mbcache", "ext4"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if g.Path["ext4"] != "kernel/fs/ext4/ext4.ko.zst" {
		t.Errorf("path %q", g.Path["ext4"])
	}
	if _, err := g.Resolve([]string{"nope"}); err == nil {
		t.Error("unknown module: want error")
	}
}

func TestResolveCycle(t *testing.T) {
	g, err := ParseModulesDep(strings.NewReader("a.ko: b.ko\nb.ko: a.ko\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Resolve([]string{"a"}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err %v", err)
	}
}

func TestResolveMissingDep(t *testing.T) {
	g, err := ParseModulesDep(strings.NewReader("a.ko: b.ko\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Resolve([]string{"a"}); err == nil || !strings.Contains(err.Error(), "needed by a") {
		t.Fatalf("err %v", err)
	}
}

func TestDecompressModule(t *testing.T) {
	ko := fakeKo(t, "license=GPL", "depends=net_failover,failover-x", "name=virtio_net")
	for name, data := range map[string][]byte{
		"a.ko":     ko,
		"a.ko.xz":  xzBytes(t, ko),
		"a.ko.zst": zstBytes(t, ko),
	} {
		got, err := DecompressModule(name, data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !bytes.Equal(got, ko) {
			t.Errorf("%s: wrong data", name)
		}
	}
	if _, err := DecompressModule("a.txt", ko); err == nil {
		t.Error("want error")
	}
	deps, err := ModuleDepends(ko)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(deps, []string{"net_failover", "failover_x"}) {
		t.Errorf("deps %v", deps)
	}
	if deps, err := ModuleDepends(fakeKo(t, "depends=")); err != nil || deps != nil {
		t.Errorf("empty depends: %v %v", deps, err)
	}
}
