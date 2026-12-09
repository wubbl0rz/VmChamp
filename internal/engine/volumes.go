package engine

import (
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
func checkVolumes(vols []string) error {
	var hosts []string
	for _, v := range vols {
		host, _, _ := strings.Cut(v, ":")
		// Named volumes (Podman lists them among the binds) are no host dirs.
		if !filepath.IsAbs(host) {
			continue
		}
		hosts = append(hosts, filepath.Clean(host))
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
