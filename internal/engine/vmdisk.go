package engine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	docker "github.com/fsouza/go-dockerclient"
	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The vm backend's base disks: made in the QEMU builder from a base
// image's rootfs (vmchamp-mkdisk), cached per image in VMBasesDir, copied
// per machine (CopyVMDisk).

// Where a vm base was built (Base.Via).
const (
	ViaHost    = "host"
	ViaBuilder = "builder"
)

// Files of a vm base disk dir.
const (
	vmRootFile = "root.raw"
	// vmOverlayFile is a qcow2 overlay: a machine's disk, a feature
	// layer's.
	vmOverlayFile = "root.qcow2"
	vmKernelFile  = "vmlinuz"
	vmInitrdFile  = "initrd"
)

// VMBaseSize is a base disk's size; machines grow theirs (CopyVMDisk,
// vmchamp-growfs at boot).
const VMBaseSize = "8G"

// MkdiskOptions are what a base disk takes from the distro.
type MkdiskOptions struct {
	Ext4Opts []string // plan's (*Distro).Ext4Opts
	Resolved bool     // resolv.conf is resolved's stub
}

// mkdiskArgv is the vmchamp-mkdisk command into out.
func mkdiskArgv(o MkdiskOptions, out string) []string {
	r := "0"
	if o.Resolved {
		r = "1"
	}
	return []string{mkdiskPath, VMBaseSize, strings.Join(o.Ext4Opts, " "), out, r}
}

// mkdiskShell is the shell command that makes the disk in a work dir on
// the data disk, from src's tar ("": stdin), and streams it back as a
// sparse tar on stdout: about the data only, and no share needed.
func mkdiskShell(src string, o MkdiskOptions) string {
	var mk []string
	for _, a := range mkdiskArgv(o, "$o") {
		if a == "$o" {
			mk = append(mk, `"$o"`)
		} else {
			mk = append(mk, shq.Quote(a))
		}
	}
	cmd := strings.Join(mk, " ") + " >&2"
	if src != "" {
		cmd = src + " | " + cmd
	}
	return `set -e; o=$(mktemp -d ` + builderDataDir + `/disk.XXXXXX); trap 'rm -rf "$o"' EXIT; ` +
		cmd + `; tar --format=posix --sparse -cf - -C "$o" ` + vmRootFile + " " + vmKernelFile + " " + vmInitrdFile
}

// builderExport is a mkdiskShell source that exports image ref from the
// builder's own dockerd: no round trip through the host. Its trap removes
// the container and the work dir.
func builderExport(ref string) string {
	return `c=$(docker create --entrypoint /bin/true ` + shq.Quote(ref) + `); ` +
		`trap 'docker rm -f "$c" >/dev/null; rm -rf "$o"' EXIT; docker export "$c"`
}

// VMBasesDir is <cache>/vmchamp/vm/bases.
func VMBasesDir() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "bases"), nil
}

// VMBaseFiles are a base disk's files, or a feature layer's (vmlayer.go):
// Root is root.raw (Format raw) or a layer's root.qcow2 (Format qcow2)
// on its base's.
type VMBaseFiles struct {
	Dir, Root, Kernel, Initrd string
	Format                    string
}

func vmBaseFiles(dir string) VMBaseFiles {
	f := VMBaseFiles{Dir: dir, Root: filepath.Join(dir, vmRootFile), Format: FormatRaw,
		Kernel: filepath.Join(dir, vmKernelFile), Initrd: filepath.Join(dir, vmInitrdFile)}
	if q := filepath.Join(dir, vmOverlayFile); exists(q) {
		f.Root, f.Format = q, FormatQcow2
	}
	return f
}

// exists tells whether there is something at p.
func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// complete tells whether all files are there; a layer's (qcow2) also
// its backing files: a layer whose base is gone (or which names its
// base by a path that no longer is: a cache moved or copied elsewhere)
// is no layer, it is made again.
func (f VMBaseFiles) complete() bool {
	for _, p := range []string{f.Root, f.Kernel, f.Initrd} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	if f.Format == FormatQcow2 {
		if _, err := DiskChain(f.Root); err != nil {
			return false
		}
	}
	return true
}

// VMBaseOf is b's disk, if it is there.
func VMBaseOf(b Base) (VMBaseFiles, bool) {
	if b.Disk == "" || strings.ContainsAny(b.Disk, "/.") {
		return VMBaseFiles{}, false
	}
	dir, err := VMBasesDir()
	if err != nil {
		return VMBaseFiles{}, false
	}
	f := vmBaseFiles(filepath.Join(dir, b.Disk))
	return f, f.complete()
}

// vmDiskName is the disk dir of image id: its hex digest.
func vmDiskName(id string) string {
	_, h, ok := strings.Cut(id, ":")
	if !ok {
		h = id
	}
	return h
}

// MakeVMBase makes the disk of image ref (ID id) in the builder, from the
// rootfs of e's engine, unless it is there already. It returns the disk's
// name (Base.Disk).
//
// On the host's engine, it makes the export's container first, which
// keeps the image (the engine removes no image a container uses, nor
// prunes it), and then lets go of EngineHost (ReleaseHost): the builder
// may be busy for minutes, and the host's engine is free for others
// meanwhile. e's Cli is not to be used for anything else after it.
func (e *VMEngine) MakeVMBase(ctx context.Context, ref, id string, o MkdiskOptions) (string, error) {
	name := vmDiskName(id)
	if name == "" || strings.ContainsAny(name, "/.") {
		return "", fmt.Errorf("image %s: bad ID %q", ref, id)
	}
	dir, err := VMBasesDir()
	if err != nil {
		return "", err
	}
	if vmBaseFiles(filepath.Join(dir, name)).complete() {
		return name, nil
	}
	var x *rootfsExport
	if e.Via == ViaHost {
		if !e.hostLocked() {
			return "", fmt.Errorf("image %s: the host's engine was let go already", ref)
		}
		if x, err = newRootfsExport(ctx, e.Cli, ref); err != nil {
			return "", err
		}
		defer x.remove()
		e.ReleaseHost()
	}
	b, err := e.Builder(ctx)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// While it is made: PruneVMBases keeps it, however long that takes.
	release, ok := holdDir(tmp)
	if !ok {
		return "", fmt.Errorf("image %s: cannot lock %s", ref, tmp)
	}
	defer release()
	t := time.Now()
	run := SSHRunOptions{}
	var exported func() error
	if x == nil {
		run.Command = []string{"sh", "-c", mkdiskShell(builderExport(ref), o)}
	} else {
		r, wait := x.stream(ctx)
		// Whatever happens: the export stops (x.remove removes its
		// container).
		defer wait()
		run.Command, run.Stdin, exported = []string{"sh", "-c", mkdiskShell("", o)}, r, wait
	}
	if err := mkdisk(ctx, b.SSH(), run, tmp); err != nil {
		if exported != nil {
			if xerr := exported(); xerr != nil {
				err = xerr // the cause of a cut tar
			}
		}
		return "", fmt.Errorf("making the disk of %s: %w", ref, err)
	}
	if exported != nil {
		// A cut tar mkdisk took for whole.
		if err := exported(); err != nil {
			return "", fmt.Errorf("making the disk of %s: %w", ref, err)
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	final := filepath.Join(dir, name)
	os.RemoveAll(final) // incomplete
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	ui.Sub(e.log, "made the disk of %s in %s (%s)", ref, ui.Dur(time.Since(t)), sizeText(diskUsage(final)))
	return name, nil
}

// mkdisk runs o (mkdisk with a tar out) on t and unpacks its tar in dir.
func mkdisk(ctx context.Context, t *SSHTarget, o SSHRunOptions, dir string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	var stderr HeadBuffer
	o.Stdout, o.Stderr = pw, &stderr
	ran := make(chan error, 1)
	go func() {
		err := SSHRun(ctx, t, o)
		var xe *ExecError
		if errors.As(err, &xe) {
			xe.Output = stderr.text()
		}
		pw.CloseWithError(err)
		ran <- err
	}()
	uerr := untarDisk(pr, dir)
	if uerr != nil {
		cancel() // ends the remote side
		pr.CloseWithError(uerr)
	} else {
		io.Copy(io.Discard, pr) // tar's padding
	}
	err := <-ran
	// The remote side's failure explains a cut tar; one we canceled not.
	if err != nil && (uerr == nil || !errors.Is(err, context.Canceled)) {
		return err
	}
	return uerr
}

// untarDisk writes mkdisk's tar into dir, holes kept: only its three
// files, nothing else.
func untarDisk(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		n := strings.TrimPrefix(h.Name, "./")
		switch {
		case n != vmRootFile && n != vmKernelFile && n != vmInitrdFile:
			return fmt.Errorf("mkdisk: unexpected %q", h.Name)
		case h.Typeflag != tar.TypeReg || seen[n]:
			return fmt.Errorf("mkdisk: %q is not one regular file", h.Name)
		}
		seen[n] = true
		f, err := os.OpenFile(filepath.Join(dir, n), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = writeSparse(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if len(seen) != 3 {
		return fmt.Errorf("mkdisk: got %d of 3 files", len(seen))
	}
	return nil
}

// sparseBlock is the unit writeSparse leaves a hole for.
const sparseBlock = 4096

// writeSparse copies r to f from its start, leaving blocks of zeros as
// holes, and returns the length.
func writeSparse(f *os.File, r io.Reader) (int64, error) {
	buf := make([]byte, 1<<20)
	var off int64
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			if werr := writeNonZero(f, buf[:n], off); werr != nil {
				return off, werr
			}
			off += int64(n)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return off, err
		}
	}
	return off, f.Truncate(off)
}

// writeNonZero writes the runs of b's blocks that are not all zeros at
// off.
func writeNonZero(f *os.File, b []byte, off int64) error {
	start := -1
	for i := 0; i < len(b); i += sparseBlock {
		end := min(i+sparseBlock, len(b))
		if zero(b[i:end]) {
			if start >= 0 {
				if _, err := f.WriteAt(b[start:i], off+int64(start)); err != nil {
					return err
				}
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		_, err := f.WriteAt(b[start:], off+int64(start))
		return err
	}
	return nil
}

func zero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// rootfsExport is a container made of an image, never started, whose
// rootfs stream exports as a tar (docker export). While it is there, the
// engine keeps the image: it neither removes (without force) nor prunes
// one a container uses, and the container's rootfs stays even so. Call
// remove in any case, also after an error or with ctx canceled: else the
// container stays and pins the image.
type rootfsExport struct {
	cli     *docker.Client
	ref, id string
	removed sync.Once
}

// newRootfsExport makes the container of image ref.
func newRootfsExport(ctx context.Context, cli *docker.Client, ref string) (*rootfsExport, error) {
	c, err := cli.CreateContainer(docker.CreateContainerOptions{
		Config:  &docker.Config{Image: ref, Entrypoint: []string{"/bin/true"}, Labels: map[string]string{exportLabel: "true"}},
		Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("export %s: %w", ref, err)
	}
	return &rootfsExport{cli: cli, ref: ref, id: c.ID}, nil
}

// stream exports the rootfs as a tar. wait, once done with r, stops
// reading it and returns the export's error (none if it only broke off
// because the reader stopped early). Call it in any case: else the
// export blocks forever. It may be called more than once.
func (x *rootfsExport) stream(ctx context.Context) (r io.ReadCloser, wait func() error) {
	pr, pw := io.Pipe()
	var stopped atomic.Bool
	done := make(chan error, 1)
	go func() {
		err := x.cli.ExportContainer(docker.ExportContainerOptions{ID: x.id, OutputStream: pw, Context: ctx})
		if err != nil && stopped.Load() {
			err = nil // the reader stopped: not the export's failure
		}
		if err != nil {
			err = fmt.Errorf("export %s: %w", x.ref, err)
		}
		pw.CloseWithError(err)
		done <- err
	}()
	return pr, sync.OnceValue(func() error {
		// An export the reader no longer takes from would block forever.
		stopped.Store(true)
		pr.Close()
		return <-done
	})
}

// remove removes the container, also after Ctrl+C (ctx canceled). It may
// be called more than once.
func (x *rootfsExport) remove() {
	x.removed.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		x.cli.RemoveContainer(docker.RemoveContainerOptions{ID: x.id, Force: true, Context: ctx})
	})
}

// exportLabel marks rootfsExport's container.
const exportLabel = "vmchamp.export"

// CopyVMDisk gives a machine its disk in dir: root.qcow2, an empty qcow2
// overlay of sizeGiB (never less than the base's) whose backing file is
// base's root (the base disk's root.raw, or a feature layer's
// root.qcow2 on it), and the kernel and initrd. The machine writes only
// into its overlay: the base stays read-only below it, for every
// machine on it, and must stay as long as they do (PruneVMBases).
func CopyVMDisk(base VMBaseFiles, dir string, sizeGiB int) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	bsize, err := diskSize(base.Root, base.Format)
	if err != nil {
		return err
	}
	size := int64(sizeGiB) << 30
	if size < bsize {
		return fmt.Errorf("disk %d GiB: smaller than the base's %d MiB", sizeGiB, bsize>>20)
	}
	if err := createQcow2(filepath.Join(dir, vmOverlayFile), base.Root, base.Format, size); err != nil {
		return err
	}
	for _, f := range [][2]string{{base.Kernel, vmKernelFile}, {base.Initrd, vmInitrdFile}} {
		if err := copyDisk(f[0], filepath.Join(dir, f[1])); err != nil {
			return err
		}
	}
	return nil
}

// copyDisk copies src to a new dst (replacing one): FICLONE, else
// copySparse.
func copyDisk(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := cloneFile(out, in); err != nil {
		err = copySparse(in, out)
		if err != nil {
			out.Close()
			return err
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// copySparse copies in's data extents (SEEK_DATA, SEEK_HOLE) to out,
// whose holes stay holes, and gives out in's length.
func copySparse(in, out *os.File) error {
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	ifd := int(in.Fd())
	for off := int64(0); off < size; {
		data, err := unix.Seek(ifd, off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break // only a hole is left
		}
		if err != nil {
			return fmt.Errorf("copy %s: %w", in.Name(), err)
		}
		hole, err := unix.Seek(ifd, data, unix.SEEK_HOLE)
		if err != nil {
			return fmt.Errorf("copy %s: %w", in.Name(), err)
		}
		if _, err := io.Copy(io.NewOffsetWriter(out, data), io.NewSectionReader(in, data, hole-data)); err != nil {
			return fmt.Errorf("copy %s: %w", in.Name(), err)
		}
		off = hole
	}
	return out.Truncate(size)
}

// vmBaseGrace keeps a new disk dir no record names yet: a make running
// beside PruneVMBases may just have made it (and not locked it yet,
// holdDir) or renamed it.
const vmBaseGrace = 15 * time.Minute

// PruneVMBases removes the disk dirs in VMBasesDir that nothing needs,
// and leftovers of failed makes. A machine's disk is an overlay on the
// dir it was made of (a base disk, or a feature layer on one): that dir
// stays while the machine is there, and a layer's base with it. A layer
// no machine is on stays while its base is a recorded one (the cache for
// the next machine of those features) and no newer layer of its prekey
// supersedes it (start --recreate); a base disk stays while it is
// recorded. Failing to prune is reported to log, not an error. It
// returns how many it removed and how many bytes that freed.
func PruneVMBases(log io.Writer) (n int, freed int64) {
	dir, err := VMBasesDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	bases, err := Bases()
	if err != nil {
		ui.Sub(log, "kept the vm base disks: %v", err)
		return
	}
	machines, err := vmMachineBases()
	if err != nil {
		ui.Sub(log, "kept the vm base disks: %v", err)
		return
	}
	used := maps.Clone(machines)
	recorded := map[string]bool{}
	for _, refs := range bases {
		for _, b := range refs {
			if b.Disk != "" {
				used[b.Disk], recorded[b.Disk] = true, true
			}
		}
	}
	for name := range keptVMLayers(dir, entries, machines, recorded) {
		used[name] = true
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || used[e.Name()] || time.Since(info.ModTime()) < vmBaseGrace {
			continue
		}
		path := filepath.Join(dir, e.Name())
		// A disk MakeVMBase is still making (it holds its dir) stays.
		release, ok := holdDir(path)
		if !ok {
			continue
		}
		size := diskUsage(path)
		err = os.RemoveAll(path)
		release()
		if err != nil {
			ui.Sub(log, "kept vm base disk %.12s: %v", e.Name(), err)
			continue
		}
		n, freed = n+1, freed+size
	}
	return n, freed
}

// keptVMLayers are the layer dirs of dir (entries) that stay, and every
// dir below them, layer or base disk, by name. A layer is on a base
// disk, or a project's custom layer on a feature layer or a base disk
// (its overlay's backing file names it). One stays while a machine is
// on it (machines). With none: a feature layer stays while its base is
// recorded and no newer one of its prekey supersedes it (start
// --recreate); a custom layer while its owner file (the project's
// custom setup) is there, no newer one of that owner supersedes it and
// what it is on stays.
func keptVMLayers(dir string, entries []os.DirEntry, machines, recorded map[string]bool) map[string]bool {
	type layer struct {
		rec  *VMLayer
		on   string // the dir below it, "" not known
		done bool   // looked at (keep)
		keep bool
	}
	ls := map[string]*layer{}
	newest, newestOwner := map[string]string{}, map[string]string{}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), vmLayerPrefix) {
			continue
		}
		l := &layer{}
		if h, err := readQcow2(filepath.Join(dir, e.Name(), vmOverlayFile)); err == nil && h.Backing != "" {
			l.on = filepath.Base(filepath.Dir(h.Backing))
		}
		if r, err := readVMLayer(filepath.Join(dir, e.Name())); err == nil {
			l.rec = r
			if r.Owner == "" && r.Built > newest[r.Prekey] {
				newest[r.Prekey] = r.Built
			}
			if r.Owner != "" && r.Built > newestOwner[r.Owner] {
				newestOwner[r.Owner] = r.Built
			}
		}
		ls[e.Name()] = l
	}
	var keep func(name string, depth int) bool
	keep = func(name string, depth int) bool {
		l, ok := ls[name]
		if !ok {
			return recorded[name] // a base disk
		}
		if l.done || depth > 8 {
			return l.keep
		}
		l.done = true
		switch r := l.rec; {
		case machines[name]:
			l.keep = true
		case l.on == "":
		case r == nil || r.Owner == "":
			l.keep = recorded[l.on] && (r == nil || r.Built >= newest[r.Prekey])
		default:
			_, err := os.Stat(r.Owner)
			l.keep = err == nil && r.Built >= newestOwner[r.Owner] && keep(l.on, depth+1)
		}
		return l.keep
	}
	kept := map[string]bool{}
	for name := range ls {
		if !keep(name, 0) {
			continue
		}
		// It and all below it.
		for n, i := name, 0; n != "" && i < 10; i++ {
			kept[n] = true
			l, ok := ls[n]
			if !ok {
				break
			}
			n = l.on
		}
	}
	return kept
}

// holdDir takes an flock on dir, without waiting: ok is false if
// another process holds it (or dir cannot be opened). The lock goes with
// release, or when the process ends.
func holdDir(dir string) (release func(), ok bool) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, false
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}

// vmMachineBases are the base disks (Base.Disk) the vm machines were made
// of, by name. A machine dir whose state cannot be read is an error: its
// base is not known.
func vmMachineBases() (map[string]bool, error) {
	used := map[string]bool{}
	dir, err := VMMachinesDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return used, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		s, err := loadVMState(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if s != nil && s.Base != "" {
			used[s.Base] = true
		}
	}
	return used, nil
}

// diskUsage is what the files in dir take on disk (their blocks: holes
// do not count).
func diskUsage(dir string) int64 {
	var n int64
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		var st unix.Stat_t
		if unix.Lstat(filepath.Join(dir, e.Name()), &st) == nil {
			n += st.Blocks * 512
		}
	}
	return n
}

// sizeText is n bytes in MiB, for logs.
func sizeText(n int64) string { return strconv.FormatInt(n>>20, 10) + " MiB" }

// RemoveVMBases removes all base disks and the record of the bases
// (Bases), once no machine is left (rm --all).
func RemoveVMBases() error {
	dir, err := VMBasesDir()
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	f, err := basesFile()
	if err != nil {
		return err
	}
	if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
