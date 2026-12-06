package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGone is a goneCheck of a fake host below root: every dir on one
// device but those in devs, nothing encrypted but enc.
func fakeGone(devs map[string]uint64, enc string) *goneCheck {
	return &goneCheck{
		mounted: map[string]bool{},
		fstab:   map[string]bool{},
		dev: func(path string) (uint64, error) {
			return devs[path], nil
		},
		encrypted: func(path string) bool { return enc != "" && strings.HasPrefix(path, enc) },
	}
}

func TestGoneWhy(t *testing.T) {
	r := t.TempDir()
	mk := func(dirs ...string) {
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(r, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// src holds other projects; usb is an empty mount point without its
	// drive; media/max is where removable drives go; nfs is in fstab.
	mk("src/other", "usb", "media/max/STICK", "nfs", "nfsdir/x", "crypt/a", "mounted")
	os.Symlink(filepath.Join(r, "usb", "proj"), filepath.Join(r, "src", "link"))
	p := func(rel string) string { return filepath.Join(r, rel) }

	for _, tc := range []struct {
		name, dir string
		setup     func(g *goneCheck)
		unsure    string // part of why, "" for gone for sure
	}{
		{"parent with other projects", "src/app", nil, ""},
		{"several levels gone", "src/x/y/app", nil, ""},
		{"empty mount point", "usb/app", nil, "is empty, a mount point without its drive?"},
		{"empty, mounted", "usb/app", func(g *goneCheck) { g.mounted[p("usb")] = true }, ""},
		{"empty, a filesystem of its own", "usb/app", func(g *goneCheck) {
			g.dev = func(path string) (uint64, error) {
				if path == p("usb") {
					return 2, nil
				}
				return 1, nil
			}
		}, ""},
		{"fstab, not mounted", "nfsdir/app", func(g *goneCheck) { g.fstab[p("nfsdir")] = true }, "a mount point in /etc/fstab"},
		{"fstab, mounted", "nfsdir/app", func(g *goneCheck) { g.fstab[p("nfsdir")] = true; g.mounted[p("nfsdir")] = true }, ""},
		{"fstab below the parent", "nfsdir/share/app", func(g *goneCheck) { g.fstab[p("nfsdir/share")] = true }, "is a mount point in /etc/fstab"},
		{"removable drive gone", "media/max/USB/app", func(g *goneCheck) { g.media = []string{p("media")} }, "drives are mounted below"},
		{"removable drive there", "media/max/STICK/app", func(g *goneCheck) { g.media = []string{p("media")}; g.mounted[p("media/max/STICK")] = true }, ""},
		{"encrypted", "crypt/a/app", func(g *goneCheck) {
			g.encrypted = func(path string) bool { return strings.HasPrefix(path, p("crypt")) }
		}, "is encrypted"},
		{"link to nowhere", "src/link", nil, "is a link to what is not there"},
	} {
		g := fakeGone(nil, "")
		if tc.setup != nil {
			tc.setup(g)
		}
		why := g.why(p(tc.dir))
		if tc.unsure == "" && why != "" || tc.unsure != "" && !strings.Contains(why, tc.unsure) {
			t.Errorf("%s: why %q, want %q", tc.name, why, tc.unsure)
		}
	}
}

func TestMountPoints(t *testing.T) {
	mi := "22 1 254:0 / / rw - ext4 /dev/vda rw\n" +
		"30 22 0:40 / /media/max/My\\040Disk rw - vfat /dev/sdb1 rw\n"
	if m := mountPoints(mi, 4); !m["/"] || !m["/media/max/My Disk"] || len(m) != 2 {
		t.Errorf("mountinfo: %v", m)
	}
	fstab := "# /etc/fstab\nUUID=x / ext4 defaults 0 1\nUUID=y none swap sw 0 0\nsrv:/export /mnt/nfs/ nfs defaults 0 0\n\n"
	if m := mountPoints(fstab, 1); !m["/"] || !m["/mnt/nfs"] || len(m) != 2 {
		t.Errorf("fstab: %v", m)
	}
}

// A gone project whose directory may only look gone is reported so, with
// why; rm (Leftover.Unsure) asks before it deletes it.
func TestLeftoversUnsure(t *testing.T) {
	in, ps := leftoverFixture(t)
	in.gone = fakeGone(nil, "")
	for _, l := range leftovers(context.Background(), in) {
		if l.Label == "gone" && l.Unsure != "" {
			t.Errorf("gone for sure: %+v", l)
		}
	}
	// The other projects' dirs go: src is empty, a mount point without its drive.
	for _, name := range []string{"idle", "live", "cur", "lost"} {
		os.Remove(ps[name].Dir)
	}
	var found bool
	for _, l := range leftovers(context.Background(), in) {
		if l.Label != "gone" {
			continue
		}
		found = true
		if !strings.Contains(l.Unsure, "a mount point without its drive?") ||
			!strings.Contains(l.Detail, "project not found ("+ps["gone"].Dir+"; ") {
			t.Errorf("unsure: %+v", l)
		}
	}
	if !found {
		t.Error("gone not reported")
	}
}
