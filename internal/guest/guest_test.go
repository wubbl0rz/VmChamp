package guest

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeRoot makes Root a temp dir with files (path: content).
func fakeRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	old := Root
	Root = root
	t.Cleanup(func() { Root = old })
	for p, c := range files {
		write(t, p, c)
	}
	return root
}

func write(t *testing.T, p, c string) {
	t.Helper()
	f := path(p)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(path(p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHostname(t *testing.T) {
	var set []string
	old := sethostname
	sethostname = func(n string) error { set = append(set, n); return nil }
	defer func() { sethostname = old }()

	// None recorded yet: nothing.
	fakeRoot(t, map[string]string{"/proc/sys/kernel/hostname": "debian\n"})
	var out bytes.Buffer
	if err := Hostname(&out); err != nil || out.Len() != 0 || set != nil {
		t.Fatalf("none recorded: %v %q %v", err, out.String(), set)
	}

	fakeRoot(t, map[string]string{
		HostnameFile:                "my-proj\n",
		"/proc/sys/kernel/hostname": "debian\n",
		"/etc/hosts":                "127.0.0.1\tlocalhost # my-proj\n::1 localhost",
	})
	if err := Hostname(&out); err != nil {
		t.Fatal(err)
	}
	if got := read(t, "/etc/hostname"); got != "my-proj\n" {
		t.Errorf("/etc/hostname %q", got)
	}
	if got := read(t, "/etc/hosts"); got != "127.0.0.1\tlocalhost # my-proj\n::1 localhost\n127.0.1.1\tmy-proj\n" {
		t.Errorf("/etc/hosts %q", got)
	}
	if len(set) != 1 || set[0] != "my-proj" || !strings.Contains(out.String(), "my-proj") {
		t.Errorf("set %v, out %q", set, out.String())
	}
	// Again, the kernel's already set: nothing changes.
	write(t, "/proc/sys/kernel/hostname", "my-proj\n")
	if err := Hostname(&out); err != nil {
		t.Fatal(err)
	}
	if got := read(t, "/etc/hosts"); strings.Count(got, "my-proj") != 2 || len(set) != 1 {
		t.Errorf("again: hosts %q, set %v", got, set)
	}

	fakeRoot(t, map[string]string{HostnameFile: "a b\n"})
	if err := Hostname(&out); err == nil {
		t.Error("a bad name taken")
	}
}

// fakeMem writes the files a round reads: the memory and cache in
// MiB, refaults, PSI avg10, and a memory.reclaim.
func fakeMem(t *testing.T, totalMiB, cacheMiB, refaults int, psi string) {
	t.Helper()
	kb := func(mib int) string { return itoa(mib*1024) + " kB" }
	write(t, meminfoFile, "MemTotal:       "+kb(totalMiB)+"\nMemFree:  1 kB\nActive(file):   "+kb(cacheMiB/2)+"\nInactive(file): "+kb(cacheMiB-cacheMiB/2)+"\n")
	write(t, vmstatFile, "nr_free_pages 1\nworkingset_refault_anon 5\nworkingset_refault_file "+itoa(refaults)+"\npgfault 9\n")
	write(t, psiMemoryFile, "some avg10="+psi+" avg60=0.00 avg300=0.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
}

var itoa = strconv.Itoa

func TestReclaimRound(t *testing.T) {
	r := DefaultReclaimd
	fakeRoot(t, nil)
	write(t, memReclaimFile, "")
	reclaimed := func() string { return read(t, memReclaimFile) }

	// 8 GiB, 3 GiB cache: a step of 2% (163 MiB).
	fakeMem(t, 8192, 3072, 1000, "0.00")
	st := reclaimState{refaults: 1000}
	res, err := r.round(&st)
	if err != nil || res.n != 8192*1024*2/100 || res.wait != r.Interval || reclaimed() != "167772K" {
		t.Fatalf("step: %+v %v %q", res, err, reclaimed())
	}

	// The cache just above the 5% floor (409.6 MiB): only what is above.
	write(t, memReclaimFile, "")
	fakeMem(t, 8192, 420, 1000, "0.00")
	res, err = r.round(&st)
	if want := uint64(420*1024 - 8192*1024*5/100); err != nil || res.n != want || reclaimed() != itoa(int(want))+"K" {
		t.Fatalf("floor: %+v %v %q, want %d", res, err, reclaimed(), want)
	}

	// At the floor: nothing.
	write(t, memReclaimFile, "")
	fakeMem(t, 8192, 400, 1000, "0.00")
	if res, err = r.round(&st); err != nil || res.n != 0 || reclaimed() != "" {
		t.Fatalf("below floor: %+v %v", res, err)
	}

	// Pressure: skipped, the next round as usual.
	fakeMem(t, 8192, 3072, 1000, "0.25")
	if res, err = r.round(&st); err != nil || res.n != 0 || res.wait != r.Interval || reclaimed() != "" {
		t.Fatalf("pressure: %+v %v", res, err)
	}
	fakeMem(t, 8192, 3072, 1000, "0.10")
	if res, err = r.round(&st); err != nil || res.n == 0 {
		t.Fatalf("pressure at the limit: %+v %v", res, err)
	}

	// Refaults: up to 256 pages fine, more back off for the cooldown.
	write(t, memReclaimFile, "")
	fakeMem(t, 8192, 3072, 1256, "0.00")
	if res, err = r.round(&st); err != nil || res.n == 0 {
		t.Fatalf("256 refaults: %+v %v", res, err)
	}
	write(t, memReclaimFile, "")
	fakeMem(t, 8192, 3072, 1513, "0.00")
	if res, err = r.round(&st); err != nil || res.n != 0 || res.wait != r.Cooldown || reclaimed() != "" || !strings.Contains(res.why, "257 pages") {
		t.Fatalf("257 refaults: %+v %v", res, err)
	}
	// The counter as it is now counts from here.
	if st.refaults != 1513 {
		t.Errorf("refaults kept %d", st.refaults)
	}

	// No memory.reclaim: an error.
	os.Remove(path(memReclaimFile))
	os.Remove(filepath.Dir(path(memReclaimFile)))
	fakeMem(t, 8192, 3072, 1513, "0.00")
	if _, err = r.round(&st); err == nil {
		t.Error("no memory.reclaim, no error")
	}
}

func TestReclaimdRunNeedsCgroup(t *testing.T) {
	fakeRoot(t, nil)
	r := DefaultReclaimd
	r.Interval = time.Millisecond
	if err := r.Run(t.Context(), &bytes.Buffer{}); err == nil {
		t.Error("ran without memory.reclaim")
	}
}
