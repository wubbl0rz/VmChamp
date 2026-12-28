package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only a machine with the disk or volume gets the script. It makes a file
// system on an empty disk alone, gives a new store to the user, clears links
// into another store, and has a store that is ready left alone.
func TestNixDiskSetup(t *testing.T) {
	m := Machine{User: "max", PubKey: "k"}
	if strings.Contains(Setup(m), NixDiskSerial) {
		t.Error("Setup without the disk has the script")
	}
	m.NixDisk = true
	if !strings.Contains(Setup(m), "\n"+nixDiskSetup("max", "/home/max")+"\n") {
		t.Error("Setup lacks the script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	type state struct {
		disk          string // "" for none: a container
		blkid         int
		mounted       bool
		owner         string
		link, leadsOn bool // the home's .nix-profile, and whether it leads anywhere
	}
	run := func(s state) string {
		t.Helper()
		root := t.TempDir()
		bin, home := filepath.Join(root, "bin"), filepath.Join(root, "home")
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
		if s.disk != "" {
			put(root+"/sys/block/vdc/serial", NixDiskSerial)
			put(root+"/dev/vdc", s.disk)
		}
		put(home+"/.bashrc", "")
		if s.link {
			to := root + "/nowhere"
			if s.leadsOn {
				to = root + "/dev"
			}
			if err := os.Symlink(to, home+"/.nix-profile"); err != nil {
				t.Fatal(err)
			}
		}
		log := root + "/log"
		for _, c := range []string{"mkfs.ext4", "mount", "chown", "systemctl"} {
			put(bin+"/"+c, "#!/bin/sh\necho "+c+" >> "+log+"\n")
		}
		put(bin+"/mkdir", "#!/bin/sh\n")
		put(bin+"/stat", "#!/bin/sh\necho "+s.owner+"\n")
		put(bin+"/blkid", "#!/bin/sh\nexit "+string(rune('0'+s.blkid))+"\n")
		put(bin+"/mountpoint", "#!/bin/sh\n"+map[bool]string{true: "exit 0", false: "exit 1"}[s.mounted]+"\n")
		put(bin+"/runuser", "#!/bin/sh\nshift 3\nif [ $1 = rm ]; then echo clear >> "+log+"; exit 0; fi\nexec \"$@\"\n")
		script := strings.NewReplacer("/sys/block", root+"/sys/block", "/dev/$", root+"/dev/$").Replace(nixDiskSetup("max", home))
		c := exec.Command("sh", "-ec", script)
		c.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("the start fails with it: %v %s", err, out)
		}
		b, _ := os.ReadFile(log)
		return strings.Join(strings.Fields(string(b)), " ")
	}
	for _, c := range []struct {
		name string
		s    state
		want string
	}{
		{"a new disk", state{disk: strings.Repeat("\x00", 4096), blkid: 2, owner: "root"}, "mkfs.ext4 mount chown systemctl"},
		{"a new disk, links of an old store", state{disk: strings.Repeat("\x00", 4096), blkid: 2, owner: "root", link: true}, "mkfs.ext4 mount chown clear systemctl"},
		{"a disk with a store", state{disk: "ext4", owner: "max", link: true, leadsOn: true}, "mount systemctl"},
		{"a disk with something else", state{disk: "\x00\x00data", blkid: 2, owner: "root"}, ""},
		{"ready", state{disk: "ext4", mounted: true, owner: "max", link: true, leadsOn: true}, ""},
		{"a new volume", state{mounted: true, owner: "root"}, "chown systemctl"},
		{"a volume, links of another store", state{mounted: true, owner: "max", link: true}, "clear systemctl"},
	} {
		if got := run(c.s); got != c.want {
			t.Errorf("%s: ran %q, want %q", c.name, got, c.want)
		}
	}
}
