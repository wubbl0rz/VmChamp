package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// A "!key" label keeps the images that have key.
func TestRemoveTagsWithout(t *testing.T) {
	var removed []string
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/json"):
			if f := r.URL.Query().Get("filters"); strings.Contains(f, "!") || !strings.Contains(f, "vmchamp.base-user=max:1000") {
				t.Errorf("filters %s", f)
			}
			w.Write([]byte(`[{"Id":"a","RepoTags":["vmchamp-base:old"],"Labels":{}},` +
				`{"Id":"b","RepoTags":["vmchamp-base:vm"],"Labels":{"vmchamp.base-kind":"vm"}}]`))
		case r.Method == http.MethodDelete:
			removed = append(removed, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	RemoveTags(context.Background(), cli, "vmchamp-base", "vmchamp-base:new", []string{"vmchamp.base-user=max:1000", "!vmchamp.base-kind"}, io.Discard)
	if strings.Join(removed, " ") != "vmchamp-base:old" {
		t.Errorf("removed %v", removed)
	}
}

// Podman's names of the tags (localhost/...): the one to keep stays, the
// others go by the name the engine knows them by.
func TestRemoveTagsPodman(t *testing.T) {
	var removed []string
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/json"):
			w.Write([]byte(`[{"Id":"a","RepoTags":["localhost/vmchamp-base:old"]},` +
				`{"Id":"b","RepoTags":["localhost/vmchamp-base:new"]},` +
				`{"Id":"c","RepoTags":["docker.io/library/vmchamp-base:tagged","docker.io/library/debian:13"]}]`))
		case r.Method == http.MethodDelete:
			_, name, _ := strings.Cut(r.URL.Path, "/images/")
			removed = append(removed, name)
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	RemoveTags(context.Background(), cli, "vmchamp-base", "vmchamp-base:new", nil, io.Discard)
	if got := strings.Join(removed, " "); got != "localhost/vmchamp-base:old docker.io/library/vmchamp-base:tagged" {
		t.Errorf("removed %v", got)
	}
	for in, want := range map[string]string{"localhost/a:1": "a:1", "docker.io/library/a:1": "a:1", "docker.io/u/a:1": "u/a:1", "quay.io/u/a:1": "quay.io/u/a:1", "a:1": "a:1"} {
		if got := ShortTag(in); got != want {
			t.Errorf("ShortTag(%q) = %q, want %q", in, got, want)
		}
	}
}

// sparseFile writes data at each offset and gives the file size.
func writeSparseTest(t *testing.T, path string, size int64, data map[int64][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for off, b := range data {
		if _, err := f.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

// holesWork tells whether dir's file system keeps holes.
func holesWork(t *testing.T, dir string) bool {
	p := filepath.Join(dir, "probe")
	writeSparseTest(t, p, 64<<20, map[int64][]byte{0: []byte("x")})
	defer os.Remove(p)
	return diskUsage(dir) < 1<<20
}

func TestCopySparse(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm disks are Linux only so far; APFS keeps no holes in this copy")
	}
	t.Parallel()
	dir := t.TempDir()
	if !holesWork(t, dir) {
		t.Skip("no holes on", dir)
	}
	src := filepath.Join(dir, "src")
	// Data at the start, holes between and after it.
	data := map[int64][]byte{
		0:        bytes.Repeat([]byte("a"), 5000),
		4 << 20:  bytes.Repeat([]byte("b"), 64<<10),
		12 << 20: []byte("c"),
	}
	writeSparseTest(t, src, 16<<20, data)
	in, _ := os.Open(src)
	defer in.Close()
	sdir := filepath.Join(dir, "copy")
	os.Mkdir(sdir, 0o755)
	out, _ := os.Create(filepath.Join(sdir, "dst"))
	if err := copySparse(in, out); err != nil {
		t.Fatal(err)
	}
	out.Close()
	got, _ := os.ReadFile(out.Name())
	want, _ := os.ReadFile(src)
	if !bytes.Equal(got, want) {
		t.Fatal("content differs")
	}
	// APFS allocates holes of some MiB once it writes a file out: no holes
	// in src either.
	if u, with := diskUsage(sdir), diskUsage(dir); u > 2<<20 && with <= 2<<20 {
		t.Errorf("holes lost: %d bytes on disk", u)
	}
}

func TestCopyVMDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := vmBaseFiles(filepath.Join(dir, "base"))
	os.Mkdir(base.Dir, 0o755)
	writeSparseTest(t, base.Root, 8<<30, map[int64][]byte{1024: []byte("ext4")})
	os.WriteFile(base.Kernel, []byte("kernel"), 0o644)
	os.WriteFile(base.Initrd, []byte("initrd"), 0o644)
	m := filepath.Join(dir, "m")
	if err := CopyVMDisk(base, m, 20); err != nil {
		t.Fatal(err)
	}
	// An overlay on the base: of the machine's size, nothing of its own.
	h, err := readQcow2(filepath.Join(m, "root.qcow2"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Size != 20<<30 || h.Backing != base.Root || h.BackingFmt != FormatRaw {
		t.Errorf("overlay %+v", h)
	}
	if fi, _ := os.Stat(filepath.Join(m, "root.qcow2")); fi.Size() > 1<<20 {
		t.Errorf("overlay of %d bytes", fi.Size())
	}
	if exists(filepath.Join(m, "root.raw")) {
		t.Error("a copy of the base")
	}
	// On a layer (a qcow2 base): its format.
	layer := filepath.Join(dir, "layer")
	if err := CopyVMDisk(base, layer, 8); err != nil {
		t.Fatal(err)
	}
	lf := vmBaseFiles(layer)
	if lf.Format != FormatQcow2 || lf.Root != filepath.Join(layer, "root.qcow2") || !lf.complete() {
		t.Errorf("layer files %+v", lf)
	}
	if err := CopyVMDisk(lf, filepath.Join(dir, "m2"), 20); err != nil {
		t.Fatal(err)
	}
	if chain, err := DiskChain(filepath.Join(dir, "m2", "root.qcow2")); err != nil || len(chain) != 3 || chain[2].Path != base.Root {
		t.Errorf("chain %+v %v", chain, err)
	}
	// Its base gone from the path the layer names (a cache copied
	// elsewhere): no layer.
	if err := os.Rename(base.Root, base.Root+".moved"); err != nil {
		t.Fatal(err)
	}
	if vmBaseFiles(layer).complete() {
		t.Error("a layer without its base counts as complete")
	}
	if err := os.Rename(base.Root+".moved", base.Root); err != nil {
		t.Fatal(err)
	}
	if k, _ := os.ReadFile(filepath.Join(m, "vmlinuz")); string(k) != "kernel" {
		t.Errorf("kernel %q", k)
	}
	if k, _ := os.ReadFile(filepath.Join(m, "initrd")); string(k) != "initrd" {
		t.Errorf("initrd %q", k)
	}
	if err := CopyVMDisk(base, filepath.Join(dir, "small"), 4); err == nil {
		t.Error("a disk smaller than the base")
	}
}

func TestWriteSparse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if !holesWork(t, dir) {
		t.Skip("no holes on", dir)
	}
	in := make([]byte, 50<<20)
	copy(in[3:], "head")
	copy(in[20<<20+5:], "middle")
	in[len(in)-1] = 'z'
	sub := filepath.Join(dir, "w")
	os.Mkdir(sub, 0o755)
	f, _ := os.Create(filepath.Join(sub, "f"))
	n, err := writeSparse(f, bytes.NewReader(in[:len(in)-7]))
	f.Close()
	if err != nil || n != int64(len(in)-7) {
		t.Fatal(n, err)
	}
	got, _ := os.ReadFile(f.Name())
	if !bytes.Equal(got, in[:len(in)-7]) {
		t.Fatal("content differs")
	}
	if u := diskUsage(sub); u > 1<<20 {
		t.Errorf("not sparse: %d bytes", u)
	}
}

func TestMkdiskArgv(t *testing.T) {
	o := MkdiskOptions{Ext4Opts: []string{"-O", "^orphan_file,^metadata_csum_seed"}, Resolved: true}
	want := []string{"/usr/local/sbin/vmchamp-mkdisk", "8G", "-O ^orphan_file,^metadata_csum_seed", "/o", "1"}
	if got := mkdiskArgv(o, "/o"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("argv %q", got)
	}
	if got := mkdiskArgv(MkdiskOptions{}, "/o"); got[4] != "0" || got[2] != "" {
		t.Errorf("argv %q", got)
	}
	sh := mkdiskShell(builderExport("vmchamp-base:abc"), o)
	for _, w := range []string{
		"c=$(docker create --entrypoint /bin/true 'vmchamp-base:abc')",
		`docker export "$c" | '/usr/local/sbin/vmchamp-mkdisk' '8G' '-O ^orphan_file,^metadata_csum_seed' "$o" '1' >&2`,
		`docker rm -f "$c"`, "mktemp -d /var/lib/vmchamp-builder/disk.",
	} {
		if !strings.Contains(sh, w) {
			t.Errorf("%s: no %s", sh, w)
		}
	}
	if out, err := exec.Command("sh", "-n", "-c", sh).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v %s", err, out)
	}
}

// mkdiskShell's tar, run here with a fake mkdisk, is what untarDisk takes.
func TestMkdiskShell(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the builder disk needs GNU tar (--xattrs-include) and mkfs.ext4: Linux host")
	}
	t.Parallel()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	os.Mkdir(work, 0o755)
	fake := filepath.Join(dir, "mkdisk")
	os.WriteFile(fake, []byte(`#!/bin/sh
set -e
echo noise
[ "$4" = 1 ]
cat > "$3/vmlinuz"
echo initrd > "$3/initrd"
truncate -s 64M "$3/root.raw"
printf ext4 | dd of="$3/root.raw" bs=1 seek=1024 conv=notrunc 2>/dev/null
`), 0o755)
	sh := mkdiskShell("", MkdiskOptions{Resolved: true})
	sh = strings.ReplaceAll(strings.ReplaceAll(sh, mkdiskPath, fake), builderDataDir, work)
	cmd := exec.Command("sh", "-c", sh)
	cmd.Stdin = strings.NewReader("kernel")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := filepath.Join(dir, "got")
	os.Mkdir(got, 0o755)
	if err := untarDisk(bytes.NewReader(out), got); err != nil {
		t.Fatal(err)
	}
	if k, _ := os.ReadFile(filepath.Join(got, "vmlinuz")); string(k) != "kernel" {
		t.Errorf("vmlinuz %q", k)
	}
	b, _ := os.ReadFile(filepath.Join(got, "root.raw"))
	if len(b) != 64<<20 || string(b[1024:1028]) != "ext4" {
		t.Errorf("root.raw: %d bytes", len(b))
	}
	if len(out) > 1<<20 {
		t.Errorf("tar not sparse: %d bytes", len(out))
	}
	if ents, _ := os.ReadDir(work); len(ents) != 0 {
		t.Errorf("work dir left: %v", ents)
	}
}

// diskTar is a tar as mkdisk's: root.raw with a long run of zeros.
func diskTar(t *testing.T, names ...string) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range names {
		data := []byte(n)
		if strings.HasSuffix(n, vmKernelFile) { // on arm64 MakeVMBase looks into it
			data = append(data, make([]byte, 64)...)
			copy(data[arm64ImageMagicAt:], arm64ImageMagic)
		}
		if n == "root.raw" {
			data = make([]byte, 16<<20)
			copy(data, "superblock")
			copy(data[12<<20:], "inode")
		}
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		tw.Write(data)
	}
	tw.Close()
	return buf.Bytes()
}

func TestUntarDisk(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		names []string
		ok    bool
	}{
		{[]string{"root.raw", "vmlinuz", "initrd"}, true},
		{[]string{"./root.raw", "./vmlinuz", "./initrd"}, true},
		{[]string{"root.raw", "vmlinuz"}, false},
		{[]string{"root.raw", "vmlinuz", "initrd", "../evil"}, false},
		{[]string{"root.raw", "root.raw", "vmlinuz", "initrd"}, false},
	} {
		dir := t.TempDir()
		err := untarDisk(bytes.NewReader(diskTar(t, c.names...)), dir)
		if (err == nil) != c.ok {
			t.Errorf("%v: %v", c.names, err)
		}
	}
}

// vmEngineFake is a VMEngine whose builder is fake's sshd.
func vmEngineFake(f *fakeSSHD, via string) *VMEngine {
	return &VMEngine{Via: via, log: io.Discard, b: &QBuilder{ssh: f.target(), log: io.Discard}}
}

func TestMakeVMBase(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	f := newFakeSSHD(t)
	var cmds []string
	fail := false
	f.handle = func(cmd string, in io.Reader, out, errw io.Writer) uint32 {
		cmds = append(cmds, cmd)
		if fail {
			io.WriteString(errw, "mkfs.ext4: no space\n")
			out.Write(diskTar(t, "root.raw")[:1000])
			return 1
		}
		out.Write(diskTar(t, "root.raw", "vmlinuz", "initrd"))
		return 0
	}
	e := vmEngineFake(f, ViaBuilder)
	defer e.b.ssh.Close()
	ctx := context.Background()
	o := MkdiskOptions{Ext4Opts: []string{"-O", "^orphan_file"}, Resolved: true}
	name, err := e.MakeVMBase(ctx, "vmchamp-base:h", "sha256:0123abcd", o)
	if err != nil {
		t.Fatal(err)
	}
	if name != "0123abcd" || len(cmds) != 1 {
		t.Fatalf("name %q, cmds %q", name, cmds)
	}
	if want := sshCommand(SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", mkdiskShell(builderExport("vmchamp-base:h"), o)}}}, false); cmds[0] != want {
		t.Errorf("ran\n%s\nwant\n%s", cmds[0], want)
	}
	files, ok := VMBaseOf(Base{Disk: name})
	if !ok {
		t.Fatal("no disk in the cache")
	}
	b, _ := os.ReadFile(files.Root)
	if len(b) != 16<<20 || !bytes.HasPrefix(b, []byte("superblock")) || string(b[12<<20:12<<20+5]) != "inode" {
		t.Error("root.raw differs")
	}
	if k, _ := os.ReadFile(files.Kernel); !strings.HasPrefix(string(k), "vmlinuz") {
		t.Errorf("kernel %q", k)
	}
	// There: not made again.
	if _, err := e.MakeVMBase(ctx, "vmchamp-base:h", "sha256:0123abcd", o); err != nil || len(cmds) != 1 {
		t.Errorf("made again: %v %d", err, len(cmds))
	}

	fail = true
	_, err = e.MakeVMBase(ctx, "vmchamp-base:x", "sha256:ffff", o)
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Errorf("failed mkdisk: %v", err)
	}
	dir, _ := VMBasesDir()
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "0123abcd" {
		t.Errorf("left in the cache: %v", ents)
	}
	if _, err := e.MakeVMBase(ctx, "x", "sha256:../a", o); err == nil {
		t.Error("a bad image ID")
	}
}

// Via the host's engine, the export container goes whether the disk is
// made or not, also when mkdisk leaves part of the tar unread.
func TestMakeVMBaseViaHostRemovesExport(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, c := range []struct {
		name       string
		body       []byte // the export, nil: endless
		fail, read bool   // mkdisk fails; reads all its stdin
		xfail      bool   // the export fails (a cut tar mkdisk takes for whole)
		cancel     bool   // Ctrl+C while mkdisk reads
	}{
		{name: "made", body: []byte("rootfs tar"), read: true},
		{name: "made, tar not read to the end"},
		{name: "mkdisk fails", body: []byte("rootfs tar"), fail: true, read: true},
		{name: "mkdisk fails early", fail: true},
		{name: "export fails", read: true, xfail: true},
		{name: "ctx canceled", fail: true, cancel: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cli, removed := fakeExportEngine(t, c.body, c.xfail)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := newFakeSSHD(t)
			var got []byte
			f.handle = func(cmd string, in io.Reader, out, errw io.Writer) uint32 {
				if c.read {
					got, _ = io.ReadAll(in)
				}
				if c.cancel {
					io.CopyN(io.Discard, in, 1<<16)
					cancel()
				}
				if c.fail {
					io.WriteString(errw, "mkfs.ext4: no space\n")
					return 1
				}
				out.Write(diskTar(t, "root.raw", "vmlinuz", "initrd"))
				return 0
			}
			e := vmEngineFake(f, ViaHost)
			e.Cli = cli
			released := false
			e.hostUnlock = func() { released = true }
			defer e.b.ssh.Close()
			id := "sha256:" + strings.ReplaceAll(c.name, " ", "")
			id = strings.NewReplacer(",", "", ".", "").Replace(id)
			done := make(chan error, 1)
			go func() {
				_, err := e.MakeVMBase(ctx, "vmchamp-base:h", id, MkdiskOptions{})
				done <- err
			}()
			select {
			case err := <-done:
				if (err != nil) != (c.fail || c.xfail) {
					t.Errorf("MakeVMBase: %v", err)
				}
				if c.xfail && (err == nil || !strings.Contains(err.Error(), "export")) {
					t.Errorf("MakeVMBase: %v, want the export's error", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("MakeVMBase hangs")
			}
			if c.read && c.body != nil && string(got) != string(c.body) {
				t.Errorf("stdin %q", got)
			}
			select {
			case <-removed:
			default:
				t.Error("export container left")
			}
			if len(removed) != 0 {
				t.Error("removed twice")
			}
			if !released {
				t.Error("the host's engine not let go")
			}
			// The host's engine let go: no other export through it.
			if _, err := e.MakeVMBase(context.Background(), "vmchamp-base:h", id+"2", MkdiskOptions{}); err == nil || !strings.Contains(err.Error(), "let go") {
				t.Errorf("MakeVMBase after ReleaseHost: %v", err)
			}
		})
	}
}

// From the host's engine, the rootfs tar goes in on stdin.
func TestMkdiskStdin(t *testing.T) {
	t.Parallel()
	f := newFakeSSHD(t)
	var got []byte
	f.handle = func(cmd string, in io.Reader, out, errw io.Writer) uint32 {
		got, _ = io.ReadAll(in)
		out.Write(diskTar(t, "root.raw", "vmlinuz", "initrd"))
		return 0
	}
	tg := f.target()
	defer tg.Close()
	dir := t.TempDir()
	o := SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", mkdiskShell("", MkdiskOptions{})}, Stdin: strings.NewReader("rootfs tar")}}
	if err := mkdisk(context.Background(), tg, o, dir); err != nil {
		t.Fatal(err)
	}
	if string(got) != "rootfs tar" {
		t.Errorf("stdin %q", got)
	}
}

func TestPruneVMBases(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, _ := VMBasesDir()
	old := time.Now().Add(-time.Hour)
	for _, n := range []string{"used", "unused", "young", ".new-x", "other", "machine's"} {
		p := filepath.Join(dir, n)
		os.MkdirAll(p, 0o755)
		os.WriteFile(filepath.Join(p, "root.raw"), []byte("disk"), 0o644)
		if n != "young" {
			os.Chtimes(p, old, old)
		}
	}
	if err := SetBase("docker:e", "vmchamp-base:a", Base{ID: "sha256:used", Owner: "max:1000/debian/vm", Disk: "used", Via: ViaHost}, false); err != nil {
		t.Fatal(err)
	}
	// The same base of another engine has a disk of its own.
	if err := SetBase("docker:builder", "vmchamp-base:a", Base{ID: "sha256:other", Owner: "max:1000/debian/vm", Disk: "other", Via: ViaBuilder}, false); err != nil {
		t.Fatal(err)
	}
	// A machine's base without a record stays while the machine is there.
	mdir, _ := VMMachinesDir()
	m := &vmState{Name: "vmchamp-p", Base: "machine's"}
	if err := os.MkdirAll(filepath.Join(mdir, m.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.save(filepath.Join(mdir, m.Name)); err != nil {
		t.Fatal(err)
	}
	n, freed := PruneVMBases(io.Discard)
	if n != 2 || freed <= 0 {
		t.Errorf("pruned %d, freed %d", n, freed)
	}
	var left []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != "machine's other used young" {
		t.Errorf("left %v", left)
	}
	// A machine whose state cannot be read: nothing goes.
	if err := os.WriteFile(filepath.Join(mdir, m.Name, vmStateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _ := PruneVMBases(io.Discard); n != 0 {
		t.Errorf("pruned %d beside a broken machine state", n)
	}
	os.RemoveAll(filepath.Join(mdir, m.Name))
	if n, _ := PruneVMBases(io.Discard); n != 1 {
		t.Errorf("pruned %d once the machine is gone, want its base", n)
	}
	ents, _ = os.ReadDir(dir)
	left = nil
	for _, e := range ents {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != "other used young" {
		t.Errorf("left %v", left)
	}
	if b, ok := LookupBase("docker:e", "vmchamp-base:a"); !ok || b.Disk != "used" || b.Via != ViaHost {
		t.Errorf("record %+v", b)
	}
	if _, ok := VMBaseOf(Base{Disk: "used"}); ok {
		t.Error("an incomplete disk dir counts")
	}
	if err := RemoveVMBases(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("bases left")
	}
}

// A disk dir MakeVMBase is still making (it holds its dir) stays,
// however old; once let go, it is a leftover of a failed make.
func TestPruneVMBasesMaking(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, _ := VMBasesDir()
	p := filepath.Join(dir, ".new-123")
	os.MkdirAll(p, 0o755)
	os.WriteFile(filepath.Join(p, "root.raw"), []byte("disk"), 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(p, old, old)
	release, ok := holdDir(p)
	if !ok {
		t.Fatal("cannot hold")
	}
	if n, _ := PruneVMBases(io.Discard); n != 0 {
		t.Errorf("pruned %d while it is made", n)
	}
	if _, err := os.Stat(filepath.Join(p, "root.raw")); err != nil {
		t.Errorf("gone while it is made: %v", err)
	}
	release()
	if n, _ := PruneVMBases(io.Discard); n != 1 {
		t.Errorf("pruned %d once let go", n)
	}
}

// fakeExportEngine answers rootfsExport with container "c1" exporting body (nil: endless;
// fail: a 500); removed gets a value per removal of c1.
func fakeExportEngine(t *testing.T, body []byte, fail bool) (*docker.Client, <-chan string) {
	removed := make(chan string, 10)
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
			var o struct{ Labels map[string]string }
			json.NewDecoder(r.Body).Decode(&o)
			if o.Labels[exportLabel] != "true" {
				t.Errorf("labels %v", o.Labels)
			}
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"Id":"c1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/c1/export"):
			if fail {
				http.Error(w, "no space left", http.StatusInternalServerError)
				return
			}
			if body != nil {
				w.Write(body)
				return
			}
			chunk := make([]byte, 64<<10)
			for r.Context().Err() == nil {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/c1"):
			if f := r.URL.Query().Get("force"); f != "1" && f != "true" {
				t.Errorf("remove without force: %s", r.URL.RawQuery)
			}
			removed <- "c1"
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	return cli, removed
}

// rootfsExport's wait returns however the export ends (read whole, reader stops early as
// when mkdisk fails, ctx canceled, export fails), never hangs, and is safe to call twice;
// remove removes the container once, also with ctx canceled.
func TestRootfsExportRemovesContainer(t *testing.T) {
	cases := []struct {
		name    string
		body    []byte // nil: endless
		fail    bool
		read    int64 // bytes to read, -1 all
		cancel  bool
		wantErr bool
	}{
		{name: "read all", body: []byte("rootfs tar"), read: -1},
		{name: "reader stops early", read: 1 << 20},
		{name: "nothing read", read: 0},
		// The error is the cancel's or none (wait stopped reading first):
		// the caller has ctx's.
		{name: "ctx canceled", read: 1 << 16, cancel: true},
		{name: "export fails", fail: true, read: -1, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, removed := fakeExportEngine(t, c.body, c.fail)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			x, err := newRootfsExport(ctx, cli, "vmchamp-base:x")
			if err != nil {
				t.Fatal(err)
			}
			r, wait := x.stream(ctx)
			if c.read < 0 {
				got, _ := io.ReadAll(r)
				if c.body != nil && string(got) != string(c.body) {
					t.Errorf("read %q", got)
				}
			} else if _, err := io.CopyN(io.Discard, r, c.read); err != nil {
				t.Fatal(err)
			}
			if c.cancel {
				cancel()
			}
			done := make(chan error, 1)
			go func() { done <- wait() }()
			select {
			case err := <-done:
				if (err != nil) != c.wantErr && !c.cancel {
					t.Errorf("wait: %v, want an error %v", err, c.wantErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("wait hangs")
			}
			if err2 := wait(); (err2 != nil) != c.wantErr && !c.cancel {
				t.Errorf("second wait: %v", err2)
			}
			x.remove()
			select {
			case <-removed:
			default:
				t.Error("export container not removed")
			}
			x.remove()
			if len(removed) != 0 {
				t.Error("removed twice")
			}
		})
	}
}
