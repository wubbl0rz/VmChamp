package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The options that keep the machine's files from reaching the host's.
func TestSSHFSArgv(t *testing.T) {
	argv := sshfsArgv("/usr/bin/sshfs", "/h/.ssh/vmchamp/p.conf", "open.p.vmchamp", "/home/u/src", "/h/mnt", true)
	if argv[0] != "/usr/bin/sshfs" || argv[1] != "open.p.vmchamp:/home/u/src" || argv[2] != "/h/mnt" {
		t.Fatalf("argv = %q", argv)
	}
	if i := slices.Index(argv, "-F"); i < 0 || argv[i+1] != "/h/.ssh/vmchamp/p.conf" {
		t.Errorf("no -F conf: %q", argv)
	}
	var opts []string
	for i, a := range argv {
		if a == "-o" {
			opts = append(opts, argv[i+1])
		}
	}
	for _, want := range []string{"transform_symlinks", "contain_symlinks", "idmap=user", "nosuid", "nodev", "noexec", "reconnect", "ServerAliveInterval=15", "ServerAliveCountMax=3", "BatchMode=yes"} {
		if !slices.Contains(opts, want) {
			t.Errorf("no -o %s: %q", want, opts)
		}
	}
	for _, bad := range []string{"follow_symlinks", "no_contain_symlinks", "allow_other", "allow_root", "suid", "dev"} {
		if slices.Contains(opts, bad) {
			t.Errorf("-o %s must not be there", bad)
		}
	}
	// An sshfs without contain_symlinks: transform_symlinks at least.
	if old := sshfsArgv("sshfs", "c", "open.p.vmchamp", "/home/u", "/m", false); !slices.Contains(old, "transform_symlinks") || slices.Contains(old, "contain_symlinks") {
		t.Errorf("no contain: %q", old)
	}
}

// contain_symlinks by sshfs -h, asked once per binary.
func TestSSHFSContain(t *testing.T) {
	old := sshfsHelp
	t.Cleanup(func() { sshfsHelp = old; clear(sshfsContains) })
	asked := 0
	sshfsHelp = func(bin string) string {
		asked++
		if bin == "new" {
			return "    -o contain_symlinks    reject absolute symlinks\n"
		}
		return "    -o transform_symlinks  transform absolute symlinks to relative\n"
	}
	clear(sshfsContains)
	if !sshfsContain("new") || !sshfsContain("new") || sshfsContain("old") || asked != 2 {
		t.Errorf("contain: asked %d", asked)
	}
}

// The remote path is absolute (sshfs transforms links only against one).
func TestMachinePath(t *testing.T) {
	for _, c := range []struct{ in, shown, remote string }{
		{"/var/log/", "/var/log", "/var/log"},
		{"~", "~", "/home/you"},
		{"~/", "~", "/home/you"},
		{"~/src", "~/src", "/home/you/src"},
		{"src/a/../b", "~/src/b", "/home/you/src/b"},
		{".", "~", "/home/you"},
	} {
		shown, remote, err := machinePath(c.in, "/home/you")
		if err != nil || shown != c.shown || remote != c.remote {
			t.Errorf("machinePath(%q) = %q %q %v, want %q %q", c.in, shown, remote, err, c.shown, c.remote)
		}
	}
	for _, in := range []string{"", "~root/x", "../etc", "a\nb"} {
		if _, _, err := machinePath(in, "/home/you"); err == nil {
			t.Errorf("machinePath(%q): no error", in)
		}
	}
}

func TestMountType(t *testing.T) {
	info := `22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
90 22 0:50 / /home/u/mnt\040x rw,nosuid,nodev - fuse.sshfs p.vmchamp:src rw,user_id=1000
91 22 0:51 / /home/u/tmp rw - tmpfs tmpfs rw
`
	for path, want := range map[string]string{"/": "ext4", "/home/u/mnt x": "fuse.sshfs", "/home/u/tmp": "tmpfs"} {
		if got, ok := mountType(info, path); !ok || got != want {
			t.Errorf("mountType(%q) = %q %v, want %q", path, got, ok, want)
		}
	}
	if _, ok := mountType(info, "/home/u"); ok {
		t.Error("/home/u is no mount point")
	}
}

// sshfsFake swaps the seams: mounts and unmounts change a fake
// mountinfo, nothing is run. busy: the first plain unmount fails busy.
type sshfsFake struct {
	info    map[string]string // mount point: type
	mounted [][]string        // the argvs of sshfs
	unmount [][]string        // the args of fusermount
	busy    bool
	failRun error
}

func fakeSSHFS(t *testing.T) *sshfsFake {
	t.Helper()
	f := &sshfsFake{info: map[string]string{}}
	old := []any{sshfsLookPath, sshfsMount, sshfsUnmount, sshfsMountInfo, sshfsOSRelease, sshfsHelp}
	t.Cleanup(func() {
		sshfsHelp = old[5].(func(string) string)
		clear(sshfsContains)
		sshfsLookPath = old[0].(func(string) (string, error))
		sshfsMount = old[1].(func([]string) error)
		sshfsUnmount = old[2].(func(string, ...string) (string, error))
		sshfsMountInfo = old[3].(func() (string, error))
		sshfsOSRelease = old[4].(func() string)
	})
	sshfsLookPath = func(b string) (string, error) { return "/usr/bin/" + b, nil }
	sshfsMount = func(argv []string) error {
		if f.failRun != nil {
			return f.failRun
		}
		f.mounted = append(f.mounted, argv)
		f.info[argv[2]] = sshfsType
		return nil
	}
	sshfsUnmount = func(bin string, args ...string) (string, error) {
		f.unmount = append(f.unmount, append([]string{bin}, args...))
		if f.busy && !slices.Contains(args, "-z") {
			return "fusermount3: failed to unmount /x: Device or resource busy\n", errors.New("exit status 1")
		}
		delete(f.info, args[len(args)-1])
		return "", nil
	}
	sshfsMountInfo = func() (string, error) {
		var b strings.Builder
		b.WriteString("22 1 8:1 / / rw - ext4 /dev/sda1 rw\n")
		for path, typ := range f.info {
			fmt.Fprintf(&b, "90 22 0:50 / %s rw - %s x rw\n", strings.ReplaceAll(path, " ", `\040`), typ)
		}
		return b.String(), nil
	}
	sshfsOSRelease = func() string { return "ID=fedora\n" }
	sshfsHelp = func(string) string { return "-o contain_symlinks\n" }
	clear(sshfsContains)
	return f
}

// sshfsEnv is a project dir, a cache dir and its machine's ssh entry.
func sshfsEnv(t *testing.T) (*project.Project, string, string) {
	t.Helper()
	if err := sshfsSupported(); err != nil {
		t.Skip(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	pdir := filepath.Join(root, "proj")
	os.MkdirAll(pdir, 0o755)
	conf := filepath.Join(root, "p.conf")
	os.WriteFile(conf, []byte("Host p.vmchamp\n"), 0o600)
	return project.At(pdir), root, conf
}

var sshfsRunning = &engine.Machine{Name: "vmchamp-proj", State: "running"}

func TestOpenSSHFSRefusals(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	f := fakeSSHFS(t)
	full := filepath.Join(root, "full")
	os.MkdirAll(full, 0o755)
	os.WriteFile(filepath.Join(full, "a"), nil, 0o644)
	mp := filepath.Join(root, "mp")
	os.MkdirAll(mp, 0o755)
	f.info[mp] = "tmpfs"
	file := filepath.Join(root, "file")
	os.WriteFile(file, nil, 0o644)
	stopped := &engine.Machine{Name: "vmchamp-proj", State: "stopped"}
	for _, c := range []struct {
		why  string
		m    *engine.Machine
		host string
		want string
	}{
		{"not empty", sshfsRunning, full, "not empty"},
		{"in the project", sshfsRunning, filepath.Join(p.Dir, "mnt"), "project dir"},
		{"the project itself", sshfsRunning, p.Dir, "project dir"},
		{"a mount point", sshfsRunning, mp, "mount point already"},
		{"a file", sshfsRunning, file, "not a directory"},
		{"no parent", sshfsRunning, filepath.Join(root, "no", "dir"), "parent"},
		{"stopped", stopped, filepath.Join(root, "new"), "stopped"},
		{"no machine", nil, filepath.Join(root, "new"), "has no machine"},
	} {
		err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: c.m, conf: conf, machine: "~/src", host: c.host})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.why, err, c.want)
		}
	}
	if len(f.mounted) > 0 {
		t.Errorf("mounted %q", f.mounted)
	}
	if _, err := os.Stat(filepath.Join(root, "new")); err == nil {
		t.Error("a refused open made its dir")
	}
	// No sshfs: the package for the host's distro.
	sshfsLookPath = func(string) (string, error) { return "", errors.New("not found") }
	err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "~/src", host: filepath.Join(root, "new")})
	if err == nil || !strings.Contains(err.Error(), "fuse-sshfs") {
		t.Errorf("no sshfs: %v", err)
	}
}

func TestSSHFSInstallHint(t *testing.T) {
	for osr, want := range map[string]string{
		"ID=debian\n": "apt install sshfs",
		"ID=linuxmint\nID_LIKE=\"ubuntu debian\"": "apt install sshfs",
		"ID=fedora\n":                           "dnf install fuse-sshfs",
		"ID=almalinux\nID_LIKE=\"rhel centos\"": "dnf install fuse-sshfs",
		"ID=cachyos\n":                          "pacman -S sshfs",
		"ID=opensuse-tumbleweed\nID_LIKE=suse":  "zypper install sshfs",
		"ID=gentoo\n":                           "fuse-sshfs on Fedora",
	} {
		if got := sshfsInstallHint(osr); !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", osr, got, want)
		}
	}
}

// open mounts and records; the record drops what is no longer mounted;
// close (stop's and rm's closeSSHFS too) unmounts, removes the dir it
// made and the record.
func TestSSHFSOpenRecordClose(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	f := fakeSSHFS(t)
	made := filepath.Join(root, "made")
	empty := filepath.Join(root, "empty")
	os.MkdirAll(empty, 0o755)
	var out strings.Builder
	for _, o := range [][2]string{{"~/src", made}, {"/var/log", empty}} {
		if err := openSSHFS(&out, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: o[0], host: o[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(made); err != nil || !fi.IsDir() {
		t.Fatalf("open did not make %s", made)
	}
	if !strings.Contains(out.String(), "opened") || !strings.Contains(out.String(), "the machine serves") ||
		!strings.Contains(out.String(), "core.fsmonitor=false") || strings.Contains(out.String(), "no contain_symlinks") {
		t.Errorf("out: %s", out.String())
	}
	if len(f.mounted) != 2 || f.mounted[0][1] != "open.proj.vmchamp:"+p.VMHome()+"/src" || f.mounted[1][1] != "open.proj.vmchamp:/var/log" {
		t.Fatalf("mounted %q", f.mounted)
	}
	got := sshfsOf(p)
	if len(got) != 2 || got[0].Machine != "~/src" || !got[0].Made || got[1].Made {
		t.Fatalf("record %+v", got)
	}
	if line := sshfsLine(p); !strings.Contains(line, "← ~/src") || !strings.Contains(line, "← /var/log") {
		t.Errorf("status line %q", line)
	}
	// Unmounted by hand: dropped on read, the file rewritten.
	delete(f.info, empty)
	if got := sshfsOf(p); len(got) != 1 || got[0].Host != made {
		t.Fatalf("stale kept: %+v", got)
	}
	path, _ := p.SSHFSFile()
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "/var/log") {
		t.Errorf("record not rewritten: %s", b)
	}
	// Mounted again, then closed busy: lazily, and it says so.
	if err := openSSHFS(&out, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "/var/log", host: empty}); err != nil {
		t.Fatal(err)
	}
	f.busy = true
	lines, errs := closeSSHFS(p)
	if len(errs) > 0 || len(lines) != 2 {
		t.Fatalf("closeSSHFS = %q %v", lines, errs)
	}
	for _, l := range lines {
		if !strings.Contains(l, "lazily") {
			t.Errorf("busy close says nothing: %q", l)
		}
	}
	if !slices.ContainsFunc(f.unmount, func(a []string) bool { return slices.Equal(a, []string{"/usr/bin/fusermount3", "-u", "-z", made}) }) {
		t.Errorf("unmounts %q", f.unmount)
	}
	if _, err := os.Stat(made); err == nil {
		t.Error("the dir open made is still there")
	}
	if _, err := os.Stat(empty); err != nil {
		t.Error("the user's own dir went")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the record is still there")
	}
}

// close HOST_DIR finds the mount of any machine; fusermount when there
// is no fusermount3; a failed unmount keeps the record.
func TestCloseSSHFSDir(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	f := fakeSSHFS(t)
	dir := filepath.Join(root, "m")
	if err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "~", host: dir}); err != nil {
		t.Fatal(err)
	}
	if err := closeSSHFSDir(io.Discard, filepath.Join(root, "other")); err == nil || !strings.Contains(err.Error(), "no open sshfs mount") {
		t.Errorf("unknown dir: %v", err)
	}
	sshfsUnmount = func(bin string, args ...string) (string, error) {
		return "fusermount: entry not found\n", errors.New("exit status 1")
	}
	if err := closeSSHFSDir(io.Discard, dir); err == nil {
		t.Error("a failed unmount is no error")
	}
	if len(sshfsOf(p)) != 1 {
		t.Error("a failed close dropped the record")
	}
	sshfsLookPath = func(b string) (string, error) {
		if b == "fusermount3" {
			return "", errors.New("not found")
		}
		return "/bin/" + b, nil
	}
	var used string
	sshfsUnmount = func(bin string, args ...string) (string, error) {
		used = bin
		delete(f.info, args[len(args)-1])
		return "", nil
	}
	var out strings.Builder
	if err := closeSSHFSDir(&out, dir); err != nil {
		t.Fatal(err)
	}
	if used != "/bin/fusermount" || !strings.Contains(out.String(), "closed") {
		t.Errorf("used %q, said %q", used, out.String())
	}
	if len(sshfsOf(p)) != 0 {
		t.Error("record kept")
	}
}

// A failed sshfs removes the dir open made and records nothing.
func TestOpenSSHFSFails(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	f := fakeSSHFS(t)
	f.failRun = errors.New("read: Connection reset by peer")
	dir := filepath.Join(root, "m")
	err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: sshfsRunning, conf: conf, machine: "~", host: dir})
	if err == nil || !strings.Contains(err.Error(), "Connection reset") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("dir kept")
	}
	if len(sshfsOf(p)) != 0 {
		t.Error("recorded")
	}
}

func TestIndented(t *testing.T) {
	var b strings.Builder
	w := &indented{w: &b}
	fmt.Fprint(w, "a\nb")
	fmt.Fprint(w, "c\n")
	if b.String() != "  a\n  bc\n" {
		t.Errorf("%q", b.String())
	}
}

// stop and rm close the machine's sshfs mounts first (the seams: nothing
// is unmounted for real).
func TestStopAndRmCloseSSHFS(t *testing.T) {
	if err := sshfsSupported(); err != nil {
		t.Skip(err)
	}
	e := fakeProject(t)
	f := fakeSSHFS(t)
	mnt := filepath.Join(t.TempDir(), "mnt")
	os.Mkdir(mnt, 0o700)
	record := func() {
		f.info[mnt] = sshfsType
		path, _ := e.p.SSHFSFile()
		if err := writeSSHFS(path, sshfsRecord{Name: e.p.Name, Mounts: []sshfsOpen{{Host: mnt, Machine: "~/src"}}}); err != nil {
			t.Fatal(err)
		}
	}
	record()
	out := e.run(t, stop, "-m", e.p.Dir)
	wantSaid(t, "stop", out, "stopped "+e.p.Name, "closed "+mnt+" ← "+e.p.Name+":~/src")
	if _, ok := f.info[mnt]; ok || len(f.unmount) != 1 || len(sshfsOf(e.p)) != 0 {
		t.Errorf("stop: unmounts %q, record %+v", f.unmount, sshfsOf(e.p))
	}
	record()
	f.busy = true
	out = e.run(t, rm, "--yes", "-m", e.p.Dir)
	wantSaid(t, "rm", out, "closed "+mnt, "lazily")
	if _, ok := f.info[mnt]; ok || len(sshfsOf(e.p)) != 0 {
		t.Errorf("rm: unmounts %q, record %+v", f.unmount, sshfsOf(e.p))
	}
}

// HOST_DIR in a dir the machine has from the host (its home there, an
// extra mount) is a loop: refused.
func TestOpenSSHFSRefusesMachineHome(t *testing.T) {
	p, root, conf := sshfsEnv(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	f := fakeSSHFS(t)
	home, err := p.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(root, "extra")
	os.MkdirAll(home, 0o700)
	os.MkdirAll(extra, 0o755)
	m := &engine.Machine{Name: "vmchamp-proj", State: "running", Labels: map[string]string{
		engine.SettingLabel("mounts"): "/srv/x:/vmchamp/host/srv/x:ro," + extra + ":/vmchamp/host" + extra,
	}}
	for _, host := range []string{filepath.Join(home, "mnt"), home, filepath.Join(extra, "mnt")} {
		err := openSSHFS(io.Discard, sshfsOpenReq{p: p, m: m, conf: conf, machine: "~/src", host: host})
		if err == nil || !strings.Contains(err.Error(), "makes a loop") {
			t.Errorf("%s: %v, want a refusal", host, err)
		}
	}
	if len(f.mounted) > 0 {
		t.Errorf("mounted %q", f.mounted)
	}
	// Elsewhere it opens; an sshfs without contain_symlinks warns.
	sshfsHelp = func(string) string { return "-o transform_symlinks\n" }
	var out strings.Builder
	if err := openSSHFS(&out, sshfsOpenReq{p: p, m: m, conf: conf, machine: "~/src", host: filepath.Join(root, "ok")}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "warning: this sshfs has no contain_symlinks") || !slices.Contains(f.mounted[0], "transform_symlinks") {
		t.Errorf("no contain: %s %q", out.String(), f.mounted)
	}
}

// A failed sshfs (a dir missing in the machine) says why, without the
// transform_symlinks warning it prints at every mount.
func TestSSHFSSaid(t *testing.T) {
	out := "warning: transform_symlinks with contain_symlinks may reject transformed links containing '..' - consider adding -o no_contain_symlinks\nremote: No such file or directory\n"
	if got := sshfsSaid(out); got != "remote: No such file or directory" {
		t.Errorf("%q", got)
	}
	if got := sshfsSaid("warning: transform_symlinks with contain_symlinks may reject …\n"); got != "" {
		t.Errorf("only the warning: %q", got)
	}
}
