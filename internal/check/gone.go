package check

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// goneCheck tells whether a project directory os.Stat does not find is
// gone for sure, or may only look gone: on a drive or share that is not
// mounted, or in a locked encrypted folder. rm deletes a project's home
// without asking only if it is gone for sure.
type goneCheck struct {
	mounted map[string]bool // mount points of /proc/self/mountinfo
	fstab   map[string]bool // mount points of /etc/fstab
	// media are where removable drives are mounted, a dir each
	// (/media/<user>/<label>): below them a drive's dir goes with it.
	media     []string
	dev       func(path string) (uint64, error) // the device of path
	encrypted func(path string) bool            // whether path is in an encrypted folder (fscrypt)
}

// hostGoneCheck is the goneCheck of this host.
func hostGoneCheck() *goneCheck {
	return &goneCheck{
		mounted:   mountPoints(readFileString("/proc/self/mountinfo"), 4),
		fstab:     mountPoints(readFileString("/etc/fstab"), 1),
		media:     mediaDirs,
		dev:       deviceOf,
		encrypted: encrypted,
	}
}

func readFileString(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// mountPoints are the mount points in a mountinfo (field 4) or an fstab
// (field 1).
func mountPoints(table string, field int) map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(table, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) <= field || !strings.HasPrefix(f[field], "/") {
			continue
		}
		m[filepath.Clean(unescapeMount(f[field]))] = true
	}
	return m
}

// unescapeMount undoes the octal escapes of mountinfo and fstab (\040
// for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func deviceOf(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil
}

// MayOnlyLookGone is why the project directory dir, which os.Stat does
// not find, may still be there (a drive not mounted, ...), "" if it is
// gone for sure: for move --relink, which lists the projects whose
// directory is gone.
func MayOnlyLookGone(dir string) string { return hostGoneCheck().why(dir) }

// why tells why dir, which os.Stat does not find, may still be there,
// "" if it is gone for sure: its nearest existing parent is a dir that
// is no mount point waiting for its drive (in fstab but not mounted,
// empty on the filesystem of its own parent, or where removable drives
// go), is not encrypted, and no link on the way leads nowhere.
func (g *goneCheck) why(dir string) string {
	at := filepath.Clean(dir)
	missing := []string{}
	for {
		fi, err := os.Lstat(at)
		if err == nil {
			if fi.Mode()&fs.ModeSymlink != 0 {
				return at + " is a link to what is not there"
			}
			if !fi.IsDir() {
				return ""
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "cannot look at " + at
		}
		missing = append(missing, at)
		parent := filepath.Dir(at)
		if parent == at {
			return "no part of it is there"
		}
		at = parent
	}
	for _, m := range missing {
		if g.fstab[m] {
			return m + " is a mount point in /etc/fstab"
		}
	}
	if g.fstab[at] && !g.mounted[at] {
		return "nothing is mounted on " + at + ", a mount point in /etc/fstab"
	}
	for _, m := range g.media {
		if !g.mounted[at] && (at == m || filepath.Dir(at) == m) {
			return "drives are mounted below " + m
		}
	}
	if g.encrypted(at) {
		return at + " is encrypted, maybe locked"
	}
	entries, err := os.ReadDir(at)
	if err != nil {
		return "cannot look into " + at
	}
	if len(entries) == 0 && !g.mounted[at] {
		// An empty dir on its parent's filesystem is what a mount
		// point looks like without its drive.
		d, err1 := g.dev(at)
		p, err2 := g.dev(filepath.Dir(at))
		if err1 != nil || err2 != nil || d == p {
			return at + " is empty, a mount point without its drive?"
		}
	}
	return ""
}
