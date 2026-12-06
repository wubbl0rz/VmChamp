package engine

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// checkVolumes refuses volumes ("host:guest[:ro]") of which one lies in
// another (a cloned machine's /work, the dir work in its home): the
// machine writes in the outer one and could have put a symlink where the
// inner one is, or on the way to it, and the engine or virtiofsd follows
// it when it mounts the inner one, so that a dir of the host anywhere
// (~/.ssh) would be the machine's. Each part of the inner path below the
// outer one must be a real directory. Checked before every start, with
// the machine not running: nothing of it can change the dirs then.
func checkVolumes(vols []string) error {
	var hosts []string
	for _, v := range vols {
		host, _, _ := strings.Cut(v, ":")
		// A named volume (Podman's inspect lists them among the binds:
		// the anonymous one of /var/lib/vmchamp-podman, vmchamp-boot-*)
		// is the engine's, no dir of the host's tree.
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
	// Each one by its recorded real path, which has no symlink: one
	// there now was put there since (pinError). The engines follow
	// links when they mount: Docker and Podman resolve the bind's source
	// at each container start themselves (no fd of ours reaches them),
	// so this is checked right before create and before each start; the
	// vm backend checks again that virtiofsd serves the very dir
	// (VMShare.Pin).
	for _, h := range hosts {
		f, err := fsutil.OpenDirNoFollow(h)
		if err != nil {
			return fmt.Errorf("volume %s: %w", h, pinError(err))
		}
		f.Close()
	}
	return nil
}
