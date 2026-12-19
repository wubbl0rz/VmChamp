package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// status's disk line: the own disk (of its size for a vm), the home as an
// aside; nothing when nothing was measured.
func TestStatusDiskLine(t *testing.T) {
	for _, c := range []struct {
		sd   statusDisk
		want string
	}{
		{statusDisk{}, ""},
		{statusDisk{disk: engine.Disk{Used: 3 << 29, Size: 30 << 30}, hasDisk: true}, "1.5 GiB of 30.0 GiB"},
		{statusDisk{disk: engine.Disk{Used: 3 << 29, Size: 30 << 30}, hasDisk: true, home: 5 << 20, hasHome: true}, "1.5 GiB of 30.0 GiB · home 5.0 MiB"},
		{statusDisk{disk: engine.Disk{Used: 120 << 20}, hasDisk: true, home: 0, hasHome: true}, "120 MiB · home 0 B"},
		{statusDisk{home: 5 << 20, hasHome: true}, "home 5.0 MiB"},
	} {
		if got := ui.Plain(c.sd.line()); got != c.want {
			t.Errorf("%+v: %q, want %q", c.sd, got, c.want)
		}
	}
}

// ls has a disk column (own disk only) once a backend tells; status a disk
// line with the size and the home, and the machine line then no size;
// unattended ls and status carry the bytes.
func TestDiskUse(t *testing.T) {
	e := fakeProject(t)
	defer func(s []func(*check.Env) check.Section) { statusSections = s }(statusSections)
	statusSections = nil

	out := e.run(t, ls)
	if strings.Contains(strings.SplitN(out, "\n", 2)[0], "disk") {
		t.Errorf("ls with no disk known has a disk column:\n%s", out)
	}

	e.vm.mu.Lock()
	e.vm.disks = map[string]engine.Disk{e.p.VM(): {Used: 3 << 29, Size: 30 << 30}}
	e.vm.mu.Unlock()
	home, err := e.p.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "f"), make([]byte, 64<<10), 0o644); err != nil {
		t.Fatal(err)
	}

	out = e.run(t, ls)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "  name ") || !strings.Contains(lines[0], "  disk  ") ||
		!strings.Contains(lines[1], "  1.5 GiB  ") || strings.Contains(lines[1], "of 30") {
		t.Errorf("ls:\n%s", out)
	}
	if i, j := strings.Index(lines[0], "disk"), strings.Index(lines[1], "1.5 GiB"); i+4 != j+7 {
		t.Errorf("disk not right-aligned:\n%s", out)
	}

	out = e.run(t, status, "-m", e.p.Dir)
	wantSaid(t, "status", out, "    disk        1.5 GiB of 30.0 GiB · home ")
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "machine ") && strings.Contains(l, "disk") {
			t.Errorf("the machine line has the disk too: %q", l)
		}
	}

	var lsOut unattendedLsOut
	if err := json.Unmarshal([]byte(e.run(t, unattendedLs)), &lsOut); err != nil {
		t.Fatal(err)
	}
	if len(lsOut.Machines) != 1 || lsOut.Machines[0].Disk == nil || *lsOut.Machines[0].Disk != 3<<29 {
		t.Errorf("unattended ls: %+v", lsOut.Machines)
	}
	var st unattendedState
	if err := json.Unmarshal([]byte(e.run(t, unattendedStatus, "-m", e.p.Dir)), &st); err != nil {
		t.Fatal(err)
	}
	if d := st.Disk; d == nil || d.Used == nil || *d.Used != 3<<29 || d.Size != 30<<30 || d.Home == nil || *d.Home < 64<<10 {
		t.Errorf("unattended status disk: %+v", d)
	}
}
