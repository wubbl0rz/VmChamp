package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// checkVolumes guards nested volumes ("host:guest[:ro]", e.g. a clone's
// /work inside its home): the machine can write a symlink into the outer
// one on the inner one's path, and the engine or virtiofsd would follow it
// and share any host dir (~/.ssh). So every part of the inner path below
// the outer one must be a real directory. Run before each start, while the
// machine is stopped and cannot change the dirs.
//
// The same holds in the machine: a volume whose guest dir lies in
// another one's (a rw mount of the setting in a read-only one; any
// volume in a machine's home) is mounted where the outer one's dir on
// the host leads; had the machine made a part of that way a symlink
// (~/ai -> /etc), the engine, or the guest's mount, would follow it and
// put the volume over a dir of the machine's own system (a rw one over
// /etc/sudoers.d). So each part of that way, on the host, must be a
// real directory; a part not there is made (by vmchamp, not by the
// engine as root).
func checkVolumes(vols []string) error {
	var hosts []string
	type vol struct{ host, guest string }
	var all []vol
	for _, v := range vols {
		f := strings.Split(v, ":")
		host := f[0]
		// Named volumes (Podman lists them among the binds) are no host dirs.
		if !filepath.IsAbs(host) {
			continue
		}
		hosts = append(hosts, filepath.Clean(host))
		if len(f) >= 2 && filepath.IsAbs(f[1]) {
			all = append(all, vol{filepath.Clean(host), filepath.Clean(f[1])})
		}
	}
	for _, inner := range all {
		for _, outer := range all {
			rel, err := filepath.Rel(outer.guest, inner.guest)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			if err := realDirs(outer.host, outer.guest, rel); err != nil {
				return fmt.Errorf("volume %s: %w", inner.guest, err)
			}
		}
	}
	for _, inner := range hosts {
		for _, outer := range hosts {
			rel, err := filepath.Rel(outer, inner)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			cur := outer
			for _, part := range strings.Split(rel, "/") {
				cur = filepath.Join(cur, part)
				fi, err := os.Lstat(cur)
				switch {
				case err != nil:
					return fmt.Errorf("volume %s: %w", inner, err)
				case fi.Mode()&fs.ModeSymlink != 0:
					return fmt.Errorf("volume %s: %s is a symlink, made in the machine (%s is shared with it): refused, it could point anywhere on the host; remove it (rm %s) and start again", inner, cur, outer, cur)
				case !fi.IsDir():
					return fmt.Errorf("volume %s: %s is no directory: remove it and start again", inner, cur)
				}
			}
		}
	}
	// Recorded paths are symlink-free, so a symlink now was planted since
	// (pinError). Docker and Podman resolve bind sources themselves at each
	// start (no fd of ours reaches them), hence the check right before; the
	// vm backend also checks virtiofsd serves the very dir (VMShare.Pin).
	for _, h := range hosts {
		f, err := fsutil.OpenDirNoFollow(h)
		if err != nil {
			return fmt.Errorf("volume %s: %w", h, pinError(err))
		}
		f.Close()
	}
	return nil
}

// realDirs makes sure that each part of rel below the host dir host
// (the machine's guest, there) is a real directory, making the ones not
// there; the error says the part by its path in the machine.
func realDirs(host, guest, rel string) error {
	cur, gcur := host, guest
	for _, part := range strings.Split(rel, "/") {
		cur, gcur = filepath.Join(cur, part), filepath.Join(gcur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			fi, err = os.Lstat(cur)
		}
		switch {
		case err != nil:
			return err
		case fi.Mode()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s in the machine is a symlink (%s on the host): refused, a mount would follow it anywhere in the machine; remove it (rm %s in the machine) and start again", gcur, cur, gcur)
		case !fi.IsDir():
			return fmt.Errorf("%s in the machine is no directory (%s on the host): remove it and start again", gcur, cur)
		}
	}
	return nil
}
