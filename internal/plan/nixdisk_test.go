package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only a machine with the disk gets the script. It makes a file system on
// an empty disk alone: one with a file system is mounted as it is, one with
// anything else on it is left alone.
func TestNixDiskSetup(t *testing.T) {
	m := Machine{User: "max", PubKey: "k"}
	if strings.Contains(Setup(m), NixDiskSerial) {
		t.Error("Setup without the disk has the script")
	}
	m.NixDisk = true
	if !strings.Contains(Setup(m), "\n"+nixDiskSetup("max")+"\n") {
		t.Error("Setup lacks the script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	run := func(disk string, blkid int, mounted bool) string {
		t.Helper()
		root := t.TempDir()
		bin := filepath.Join(root, "bin")
		put := func(path, text string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		put(root+"/sys/block/vda/serial", "vmchamp-root")
		put(root+"/sys/block/vdc/serial", NixDiskSerial)
		put(root+"/dev/vdc", disk)
		log := root + "/log"
		for _, c := range []string{"mkfs.ext4", "mount", "chown", "rmdir", "runuser", "systemctl", "mkdir"} {
			put(bin+"/"+c, "#!/bin/sh\necho "+c+" >> "+log+"\n")
		}
		put(bin+"/blkid", "#!/bin/sh\nexit "+string(rune('0'+blkid))+"\n")
		put(bin+"/mountpoint", "#!/bin/sh\n"+map[bool]string{true: "exit 0", false: "exit 1"}[mounted]+"\n")
		script := strings.NewReplacer("/sys/block", root+"/sys/block", "/dev/$", root+"/dev/$").Replace(nixDiskSetup("max"))
		c := exec.Command("sh", "-ec", script)
		c.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("the start fails with it: %v %s", err, out)
		}
		b, _ := os.ReadFile(log)
		return strings.Join(strings.Fields(string(b)), " ")
	}
	for _, c := range []struct {
		name, disk string
		blkid      int
		mounted    bool
		want       string
	}{
		{"empty", strings.Repeat("\x00", 4096), 2, false, "mkfs.ext4 mkdir mount rmdir chown runuser systemctl"},
		{"a file system", "ext4", 0, false, "mkdir mount systemctl"},
		{"something else", "\x00\x00data", 2, false, ""},
		{"mounted already", "ext4", 0, true, ""},
	} {
		if got := run(c.disk, c.blkid, c.mounted); got != c.want {
			t.Errorf("%s: ran %q, want %q", c.name, got, c.want)
		}
	}
}
