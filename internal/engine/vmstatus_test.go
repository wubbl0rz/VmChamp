package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestQBuilderInfoIn(t *testing.T) {
	dir := t.TempDir()
	if i := qbuilderInfoIn(dir, "abc"); i.Cached || i.Old != 0 || i.DataSize != 0 {
		t.Fatalf("empty: %+v", i)
	}
	for _, rev := range []string{"abc", "old1"} {
		os.MkdirAll(filepath.Join(dir, rev), 0o755)
		for _, f := range []string{"root.raw", "vmlinuz", "initrd", builderSumFile} {
			os.WriteFile(filepath.Join(dir, rev, f), make([]byte, 8192), 0o644)
		}
	}
	os.MkdirAll(filepath.Join(dir, "notarev"), 0o755)
	f, _ := os.Create(filepath.Join(dir, "data.raw"))
	f.Truncate(1 << 30)
	f.WriteAt([]byte("x"), 0)
	f.Close()
	i := qbuilderInfoIn(dir, "abc")
	if !i.Cached || i.Old != 1 || i.OldBytes < 3*8192 {
		t.Errorf("images: %+v", i)
	}
	if i.DataSize != 1<<30 || i.DataUsed <= 0 || i.DataUsed >= 1<<20 {
		t.Errorf("data disk: %+v", i)
	}
	os.Remove(filepath.Join(dir, "abc", "initrd"))
	if qbuilderInfoIn(dir, "abc").Cached {
		t.Error("cached without its initrd")
	}
}

// rm --all: the downloads go, with what they took.
func TestRemoveVMDownloads(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	ours := filepath.Join(cache, "vmchamp")
	for _, p := range []string{"vmassets/0123456789ab/qemu", "vm/kernel/k.deb"} {
		os.MkdirAll(filepath.Dir(filepath.Join(ours, p)), 0o755)
		os.WriteFile(filepath.Join(ours, p), make([]byte, 64<<10), 0o644)
	}
	os.MkdirAll(filepath.Join(ours, "vm", "bases"), 0o755)
	// Another build's run uses this one: it stays.
	inUse := filepath.Join(ours, "vmassets", "fedcba987654")
	os.MkdirAll(inUse, 0o755)
	release, err := lockVersion(filepath.Join(ours, "vmassets"), "fedcba987654")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	freed, err := RemoveVMDownloads()
	if err != nil || freed < 2*64<<10 {
		t.Fatalf("freed %d, %v", freed, err)
	}
	for _, p := range []string{"vmassets/0123456789ab", "vm/kernel"} {
		if _, err := os.Stat(filepath.Join(ours, p)); err == nil {
			t.Errorf("%s still there", p)
		}
	}
	if _, err := os.Stat(filepath.Join(ours, "vm", "bases")); err != nil {
		t.Errorf("bases went too: %v", err)
	}
	if !isDir(inUse) {
		t.Error("removed the version in use")
	}
	if freed, err := RemoveVMDownloads(); err != nil || freed != 0 {
		t.Errorf("again: %d, %v", freed, err)
	}
}

func TestNoVMsReason(t *testing.T) {
	linuxTexts(t)
	bad := func() VMHost { return VMHost{} }
	good := func() VMHost { return VMHost{QEMU: "q", QEMUVersion: "10.0.1", Virtiofsd: "v"} }
	for _, tc := range []struct {
		kvm   string
		ready bool
		host  func() VMHost
		want  string
	}{
		{"no /dev/kvm", true, good, "no /dev/kvm"},
		{"", false, good, "the vm backend runs on amd64 only so far, this is " + runtime.GOARCH + ": machines are containers here"},
		{"no /dev/kvm", false, good, "the vm backend runs on amd64 only so far, this is " + runtime.GOARCH + ": machines are containers here"},
		{"", true, good, ""},
		{"", true, bad, "this vmchamp has no QEMU and virtiofsd built in (build.sh embeds them)"},
		{"", true, func() VMHost { return VMHost{QEMU: "q"} }, "no virtiofsd"},
	} {
		if got := noVMsReason(tc.kvm, tc.ready, tc.host); got != tc.want {
			t.Errorf("noVMsReason(%q, %v) = %q, want %q", tc.kvm, tc.ready, got, tc.want)
		}
	}
	if got := kvmLack(filepath.Join(t.TempDir(), "kvm")); got == "" {
		t.Error("kvmLack of a missing device")
	}
}
