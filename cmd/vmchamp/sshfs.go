package main

// vmchamp mounts open/close: a dir of the machine on the host, with the
// host's sshfs over vmchamp's own ssh entry (its pinned host key, its
// key, never the ssh agent). The machine serves the files, so it is
// untrusted: sshfsArgv's options keep its symlinks from naming host
// files (where the host's sshfs can) and its setuid bits and device
// files without effect.
//
// Each open mount is recorded per machine in vmchamp's cache
// (Project.SSHFSFile), so mounts, status, stop and rm see it; a record
// whose dir is no longer an sshfs mount is dropped on read.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Seams: tests swap them, so no test mounts or unmounts anything.
var (
	// sshfsLookPath finds sshfs and fusermount on the host.
	sshfsLookPath = exec.LookPath
	// sshfsMount runs sshfs with argv (argv[0] the binary): it returns
	// once the mount is there, sshfs goes on in the background.
	sshfsMount = runSSHFS
	// sshfsUnmount runs fusermount (bin) with args; out is what it said.
	sshfsUnmount = func(bin string, args ...string) (string, error) {
		out, err := exec.Command(bin, args...).CombinedOutput()
		return string(out), err
	}
	// sshfsHelp is what sshfs (bin) -h says: its options.
	sshfsHelp = func(bin string) string {
		out, _ := exec.Command(bin, "-h").CombinedOutput()
		return string(out)
	}
	// sshfsMountInfo is the text of /proc/self/mountinfo.
	sshfsMountInfo = readMountInfo
	// sshfsOSRelease is the text of the host's os-release.
	sshfsOSRelease = func() string {
		for _, f := range []string{"/etc/os-release", "/usr/lib/os-release"} {
			if b, err := os.ReadFile(f); err == nil {
				return string(b)
			}
		}
		return ""
	}
)

// sshfsType is the file system type of an sshfs mount in mountinfo.
const sshfsType = "fuse.sshfs"

// sshfsOpen is one open sshfs mount of a machine.
type sshfsOpen struct {
	Host    string `json:"host"`    // the mount point on the host, its real path
	Machine string `json:"machine"` // the dir in the machine: /abs, ~ or ~/rel
	Made    bool   `json:"made"`    // open made Host; close removes it again
}

// sshfsRecord is the file of a machine's open sshfs mounts.
type sshfsRecord struct {
	Name   string      `json:"name"` // the project's, for close's messages
	Mounts []sshfsOpen `json:"mounts"`
}

// sshfsArgv is the sshfs command line that mounts the machine's dir
// remote (machinePath's, absolute) at dir, over the ssh entry conf's
// alias.
//
//   - -F conf: only vmchamp's entry: its pinned host key and its key;
//     alias is the one that never forwards the ssh agent (OpenAlias).
//   - transform_symlinks: an absolute link to a place in the mount is
//     made relative; one to anywhere else still names the host's file,
//     and so does a relative one with ".." out of the mount. So also
//     contain_symlinks (contain: the host's sshfs has it): a symlink
//     whose target is absolute or has a ".." reads as an error, so none
//     names a host file (/home/you/.bashrc); without it open warns.
//     follow_symlinks stays off (the default): the host sees links as
//     links.
//   - idmap=user: the machine user's files show as the host user's.
//   - nosuid,nodev: a setuid file or a device node in the machine has no
//     effect on the host. FUSE mounts by a user get both by default
//     (fusermount adds them); they are passed so that holds anyway.
//   - noexec: nothing in the mount runs on the host directly (a script
//     with sh script.sh still does: the machine's files stay untrusted).
//   - reconnect, ServerAliveInterval/CountMax: a mount that lost its
//     connection says so within a minute and comes back when it can.
//   - BatchMode: ssh never asks (a password, a new host key).
func sshfsArgv(bin, conf, alias, remote, dir string, contain bool) []string {
	argv := []string{bin, alias + ":" + remote, dir,
		"-F", conf,
		"-o", "transform_symlinks",
	}
	if contain {
		argv = append(argv, "-o", "contain_symlinks")
	}
	return append(argv,
		"-o", "idmap=user",
		"-o", "nosuid",
		"-o", "nodev",
		"-o", "noexec",
		"-o", "reconnect",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "BatchMode=yes",
	)
}

// machinePath checks a MACHINE_PATH: absolute, or relative to the
// machine user's home (~, ~/x or x), which is home. It returns the form
// shown and recorded (/abs, ~ or ~/x) and the absolute path sshfs gets
// (sshfs transforms links only against an absolute one).
func machinePath(a, home string) (shown, remote string, err error) {
	if a == "" || strings.IndexFunc(a, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", "", fmt.Errorf("machine path %q: a path, absolute or in the machine user's home", a)
	}
	if strings.HasPrefix(a, "/") {
		c := filepath.Clean(a)
		return c, c, nil
	}
	rel := a
	switch {
	case a == "~":
		rel = ""
	case strings.HasPrefix(a, "~/"):
		rel = a[2:]
	case strings.HasPrefix(a, "~"):
		return "", "", fmt.Errorf("machine path %s: ~ is the machine user's home, ~USER is not taken", a)
	}
	if rel != "" {
		rel = filepath.Clean(rel)
	}
	if rel == "" || rel == "." {
		return "~", home, nil
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", "", fmt.Errorf("machine path %s: give it as an absolute path", a)
	}
	return "~/" + rel, home + "/" + rel, nil
}

// sshfsContains caches sshfsContain per binary, for this run.
var sshfsContains = map[string]bool{}

// sshfsSaid is sshfs's output as an error's text, without the warning
// it prints at every mount with transform_symlinks and contain_symlinks
// (sshfsArgv takes both on purpose): it has nothing to do with a failure.
func sshfsSaid(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "warning: transform_symlinks with contain_symlinks") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// sshfsContain tells whether the sshfs bin has contain_symlinks (by its
// -h; Debian's build, for one, has it on by default).
func sshfsContain(bin string) bool {
	c, ok := sshfsContains[bin]
	if !ok {
		c = strings.Contains(sshfsHelp(bin), "contain_symlinks")
		sshfsContains[bin] = c
	}
	return c
}

// sshfsInMachine is why HOST_DIR dir (a real path) is refused as being
// a dir the machine m of p has from the host (its home there, its extra
// mounts): a loop; "" if it is none of them.
func sshfsInMachine(p *project.Project, m *engine.Machine, dir string) string {
	var trees []string
	if h, err := p.HomeDir(); err == nil {
		trees = append(trees, h)
	}
	if m != nil {
		for _, v := range strings.Split(m.Labels[engine.SettingLabel("mounts")], ",") {
			if f := strings.Split(v, ":"); len(f) >= 2 && f[0] != "" {
				trees = append(trees, f[0])
			}
		}
	}
	for _, t := range trees {
		rt, err := project.RealPath(t)
		if err != nil {
			rt = t
		}
		if dir == rt || project.Within(dir, rt) {
			return tildePath(t)
		}
	}
	return ""
}

// unescapeMountInfo undoes mountinfo's octal escapes (\040 a space).
func unescapeMountInfo(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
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

// mountType is the file system type of the mount at path in info (a
// mountinfo text); false if nothing is mounted right there. The last
// one mounted there counts.
func mountType(info, path string) (string, bool) {
	typ, ok := "", false
	for line := range strings.SplitSeq(info, "\n") {
		f := strings.Fields(line)
		i := slices.Index(f, "-")
		if len(f) < 5 || i < 0 || i+1 >= len(f) {
			continue
		}
		if unescapeMountInfo(f[4]) == path {
			typ, ok = f[i+1], true
		}
	}
	return typ, ok
}

// mountedAt tells whether anything is mounted at path, and its type.
func mountedAt(path string) (string, bool) {
	info, err := sshfsMountInfo()
	if err != nil {
		return "", false
	}
	return mountType(info, path)
}

// sshfsFileOf is the record file of p's machine.
func sshfsFileOf(p *project.Project) (string, error) { return p.SSHFSFile() }

// readSSHFS reads the record at path: the mounts still open. One whose
// dir is no longer an sshfs mount (closed by hand, the host rebooted)
// is dropped, the file rewritten (removed when none is left).
func readSSHFS(path string) (sshfsRecord, error) {
	var r sshfsRecord
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		// A broken record names nothing that can be closed: start anew.
		os.Remove(path)
		return sshfsRecord{}, nil
	}
	info, ierr := sshfsMountInfo()
	if ierr != nil {
		return r, nil
	}
	n := len(r.Mounts)
	r.Mounts = slices.DeleteFunc(r.Mounts, func(o sshfsOpen) bool {
		typ, ok := mountType(info, o.Host)
		return !ok || typ != sshfsType
	})
	if len(r.Mounts) != n {
		if err := writeSSHFS(path, r); err != nil {
			return r, err
		}
	}
	return r, nil
}

// writeSSHFS writes r to path, or removes path if r has no mounts.
func writeSSHFS(path string, r sshfsRecord) error {
	if len(r.Mounts) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(path, append(b, '\n'), 0o600)
}

// sshfsOf is the open sshfs mounts of p's machine.
func sshfsOf(p *project.Project) []sshfsOpen {
	path, err := sshfsFileOf(p)
	if err != nil {
		return nil
	}
	r, _ := readSSHFS(path)
	return r.Mounts
}

// sshfsInstallHint is how to install sshfs on the host whose os-release
// is osr.
func sshfsInstallHint(osr string) string {
	t := guest.ParseOSRelease(osr)
	switch guest.FamilyOfID(t.ID, t.IDLike) {
	case "debian", "ubuntu":
		return "sudo apt install sshfs"
	case "fedora", "rhel":
		return "sudo dnf install fuse-sshfs"
	case "arch":
		return "sudo pacman -S sshfs"
	}
	if strings.Contains(t.ID, "suse") || slices.ContainsFunc(t.IDLike, func(l string) bool { return strings.Contains(l, "suse") }) {
		return "sudo zypper install sshfs"
	}
	return "the package sshfs (fuse-sshfs on Fedora and RHEL)"
}

// sshfsOpenReq is what mounts open checks and does.
type sshfsOpenReq struct {
	p       *project.Project
	m       *engine.Machine // the project's machine, nil if none
	conf    string          // its ssh entry (sshConfigPath)
	machine string          // MACHINE_PATH as given
	host    string          // HOST_DIR as given
}

// openSSHFS mounts r.machine of r.p's machine at r.host and records it.
// Refused: a HOST_DIR that is a mount point already, not empty, not a
// dir, in the project dir (the machine's /work: a loop), or whose parent
// is missing; a machine that does not run. A missing HOST_DIR is made
// (and removed again by close).
func openSSHFS(w io.Writer, r sshfsOpenReq) error {
	if err := sshfsSupported(); err != nil {
		return err
	}
	shown, remote, err := machinePath(r.machine, r.p.VMHome())
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(hostTilde(r.host))
	if err != nil {
		return err
	}
	dir, err := project.RealPath(abs)
	if err != nil {
		return err
	}
	if r.p.Dir != "" {
		pdir, err := project.RealPath(r.p.Dir)
		if err != nil {
			pdir = r.p.Dir
		}
		if rel, err := filepath.Rel(pdir, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return fmt.Errorf("%s is in the project dir, which the machine has as /work: mounting its files there makes a loop · pick a dir outside %s", tildePath(abs), tildePath(r.p.Dir))
		}
	}
	if t := sshfsInMachine(r.p, r.m, dir); t != "" {
		return fmt.Errorf("%s is in %s, which the machine has from the host: mounting its files there makes a loop · pick a dir outside it", tildePath(abs), t)
	}
	if _, ok := mountedAt(dir); ok {
		return fmt.Errorf("%s is a mount point already · pick another dir, or %s if it is a mount of vmchamp", tildePath(abs), ui.Cyan("vmchamp mounts close "+shellWord(tildePath(abs))))
	}
	made := false
	switch fi, err := os.Stat(dir); {
	case errors.Is(err, os.ErrNotExist):
		parent := filepath.Dir(dir)
		if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s: its parent %s is not there · make it first", tildePath(abs), tildePath(parent))
		}
		made = true
	case err != nil:
		return err
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory · give an empty dir, or one to make", tildePath(abs))
	default:
		ents, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(ents) > 0 {
			return fmt.Errorf("%s is not empty: the mount would hide its files · give an empty dir, or one to make", tildePath(abs))
		}
	}
	switch {
	case r.m == nil:
		return fmt.Errorf("%s has no machine · %s", r.p.Name, ui.Cyan("vmchamp start"+hereOpt(r.p)))
	case !r.m.Running():
		return fmt.Errorf("%s is %s: sshfs needs it running · %s", r.p.Name, r.m.State, ui.Cyan("vmchamp start"+hereOpt(r.p)))
	}
	if _, err := os.Stat(r.conf); err != nil {
		return fmt.Errorf("%s has no ssh entry (%s) · %s writes it", r.p.Name, tildePath(r.conf), ui.Cyan("vmchamp start"+hereOpt(r.p)))
	}
	bin, err := sshfsLookPath("sshfs")
	if err != nil {
		return fmt.Errorf("sshfs is not installed on this host · install it: %s", ui.Cyan(sshfsInstallHint(sshfsOSRelease())))
	}
	path, err := sshfsFileOf(r.p)
	if err != nil {
		return err
	}
	if made {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	contain := sshfsContain(bin)
	if err := sshfsMount(sshfsArgv(bin, r.conf, thisSetup().OpenAlias(r.p.Name), remote, dir, contain)); err != nil {
		if made {
			os.Remove(dir)
		}
		return fmt.Errorf("sshfs %s:%s: %w", r.p.Name, shown, err)
	}
	rec, err := readSSHFS(path)
	if err != nil {
		return err
	}
	rec.Name = r.p.Name
	rec.Mounts = append(slices.DeleteFunc(rec.Mounts, func(o sshfsOpen) bool { return o.Host == dir }),
		sshfsOpen{Host: dir, Machine: shown, Made: made})
	if err := writeSSHFS(path, rec); err != nil {
		return err
	}
	madeNote := ""
	if made {
		madeNote = ", made for it"
	}
	fmt.Fprintf(w, "opened %s ← %s:%s %s %s\n", tildePath(dir), r.p.Name, shown,
		ui.Dim("· the machine serves these files"+madeNote+" ·"), ui.Cyan("vmchamp mounts close "+shellWord(tildePath(dir))))
	if !contain {
		ui.Warn(w, "this sshfs has no contain_symlinks: a symlink of the machine there can name a file of the host (~/.bashrc); "+
			"look before you edit a link, copy with cp -P, not -L")
	}
	ui.Warn(w, "git there runs the repo config of the machine (core.fsmonitor, hooks) as you, a git-aware prompt too: "+
		"use git -c core.fsmonitor=false -c core.hooksPath=/dev/null there, or no git")
	return nil
}

// unmountSSHFS unmounts dir with fusermount3 (else fusermount); a busy
// one lazily (-z): it goes once nothing uses it any more.
func unmountSSHFS(dir string) (lazy bool, err error) {
	bin := ""
	for _, b := range []string{"fusermount3", "fusermount"} {
		if p, err := sshfsLookPath(b); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return false, errors.New("neither fusermount3 nor fusermount is installed (package fuse3)")
	}
	out, err := sshfsUnmount(bin, "-u", dir)
	if err == nil {
		return false, nil
	}
	if !strings.Contains(strings.ToLower(out), "busy") {
		return false, fmt.Errorf("%s -u %s: %s", filepath.Base(bin), dir, cmp.Or(strings.TrimSpace(out), err.Error()))
	}
	if out, err := sshfsUnmount(bin, "-u", "-z", dir); err != nil {
		return false, fmt.Errorf("%s -u -z %s: %s", filepath.Base(bin), dir, cmp.Or(strings.TrimSpace(out), err.Error()))
	}
	return true, nil
}

// closeOne unmounts o and removes its dir if open made it; the result
// line (closed …) or an error.
func closeOne(o sshfsOpen, name string) (string, error) {
	lazy, err := unmountSSHFS(o.Host)
	if err != nil {
		return "", err
	}
	if o.Made {
		os.Remove(o.Host) // only if empty, as it was made
	}
	line := fmt.Sprintf("closed %s ← %s:%s", tildePath(o.Host), name, o.Machine)
	if lazy {
		line += " " + ui.Yellow("lazily") + ui.Dim(" · it was busy: it goes once nothing uses it")
	}
	return line, nil
}

// closeSSHFSAt closes the open mounts of the record at path (all of
// them, or only the one at host): the result lines and what failed. The
// record keeps what could not be closed.
func closeSSHFSAt(path, host string) (lines []string, errs []error, found bool) {
	rec, err := readSSHFS(path)
	if err != nil {
		return nil, []error{err}, false
	}
	var kept []sshfsOpen
	for _, o := range rec.Mounts {
		if host != "" && o.Host != host {
			kept = append(kept, o)
			continue
		}
		found = true
		line, err := closeOne(o, rec.Name)
		if err != nil {
			errs = append(errs, err)
			kept = append(kept, o)
			continue
		}
		lines = append(lines, line)
	}
	if found {
		rec.Mounts = kept
		if err := writeSSHFS(path, rec); err != nil {
			errs = append(errs, err)
		}
	}
	return lines, errs, found
}

// closeSSHFS closes every open sshfs mount of p's machine, for stop and
// rm: what it closed and what failed, to print after their task.
func closeSSHFS(p *project.Project) ([]string, []error) {
	path, err := sshfsFileOf(p)
	if err != nil {
		return nil, nil
	}
	lines, errs, _ := closeSSHFSAt(path, "")
	return lines, errs
}

// printClosed prints closeSSHFS's results on w.
func printClosed(w io.Writer, lines []string, errs []error) {
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	for _, err := range errs {
		ui.Warn(w, "sshfs mount not closed: %v", err)
	}
}

// closeSSHFSDir is mounts close HOST_DIR: the open mount at host, of
// whichever machine opened it.
func closeSSHFSDir(w io.Writer, host string) error {
	abs, err := filepath.Abs(hostTilde(host))
	if err != nil {
		return err
	}
	dir, err := project.RealPath(abs)
	if err != nil {
		return err
	}
	for _, f := range sshfsFiles() {
		lines, errs, found := closeSSHFSAt(f, dir)
		if !found {
			continue
		}
		if len(errs) > 0 {
			return errs[0]
		}
		for _, l := range lines {
			fmt.Fprintln(w, l)
		}
		return nil
	}
	if typ, ok := mountedAt(dir); ok && typ == sshfsType {
		return fmt.Errorf("%s is an sshfs mount vmchamp did not open · unmount it with %s", tildePath(abs), ui.Cyan("fusermount3 -u "+shellWord(tildePath(abs))))
	}
	return fmt.Errorf("%s is no open sshfs mount: vmchamp mounts", tildePath(abs))
}

// hostTilde is the host path a with a leading ~ or ~/ as the user's
// home: a shell (zsh's completion, quotes) may leave the ~ to vmchamp.
func hostTilde(a string) string {
	if a != "~" && !strings.HasPrefix(a, "~/") {
		return a
	}
	home := homeDir()
	if home == "" {
		return a
	}
	return home + a[1:]
}

// sshfsFiles are the record files of every machine.
func sshfsFiles() []string {
	cache, err := project.ProjectsCacheDir()
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(cache, "*"+project.SSHFSExt))
	return files
}

// allSSHFS is every machine's open sshfs mounts (close's completion).
func allSSHFS() []sshfsOpen {
	var all []sshfsOpen
	for _, f := range sshfsFiles() {
		if r, err := readSSHFS(f); err == nil {
			all = append(all, r.Mounts...)
		}
	}
	return all
}

// sshfsLine is status's line of p's open sshfs mounts: "" for none.
func sshfsLine(p *project.Project) string {
	var ws []string
	for _, o := range sshfsOf(p) {
		ws = append(ws, tildePath(o.Host)+" ← "+o.Machine)
	}
	return strings.Join(ws, " · ")
}

// listSSHFS lists the open sshfs mounts os, indented 2.
func listSSHFS(w io.Writer, ms []sshfsOpen) {
	if len(ms) == 0 {
		fmt.Fprintf(w, "  none %s %s\n", ui.Dim("·"), ui.Cyan("vmchamp mounts open MACHINE_PATH HOST_DIR"))
		return
	}
	width := 0
	for _, o := range ms {
		width = max(width, len(tildePath(o.Host)))
	}
	for _, o := range ms {
		fmt.Fprintf(w, "  %-*s  ← %s\n", width, tildePath(o.Host), o.Machine)
	}
}
