package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The builder bootstrap (plan §10.1): a Debian rootfs as the initramfs of
// a VM whose PID 1 is vmchamp (Init), which installs the builder's root
// on a disk, once per BuilderRev.

// builderBase is the bootstrap's rootfs: the index digest, pulled for
// linux/GOARCH.
const builderBase = "debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0"

// kernelPin is a Debian linux-image .deb.
type kernelPin struct{ URL, SHA256 string }

// builderKernels are the builder's kernels by GOARCH: Debian's cloud
// kernel from snapshot.debian.org.
var builderKernels = map[string]kernelPin{
	"amd64": {
		URL:    "https://snapshot.debian.org/archive/debian-security/20261122T200302Z/pool/updates/main/l/linux-signed-amd64/linux-image-6.12.118+deb13-cloud-amd64_6.12.118-1_amd64.deb",
		SHA256: "07f23ba1de88377d700e1e2f5b2ee495ff89b0d0bb73fdbd3eac8f6b27609b9a",
	},
	// TODO: arm64: linux-image-<ver>-cloud-arm64 from linux-signed-arm64,
	// and qemu-system-aarch64 in vmargs.
	"arm64": {},
}

// bootstrapModules are loaded by Init, with their deps; builtins are
// skipped. pvpanic makes a panic end the VM (-action panic=shutdown).
var bootstrapModules = []string{"virtio_pci", "virtio_blk", "virtio_net", "ext4", "pvpanic_pci"}

// The bootstrap VM.
const (
	bootstrapName    = "vmchamp-builder-bootstrap"
	bootstrapMemMiB  = 3072 // the rootfs is in RAM
	bootstrapRootGiB = 16
	bootstrapOutMiB  = 64
	bootstrapTimeout = 30 * time.Minute
)

// BuilderImage is a bootstrapped builder in the cache: Root is a raw ext4
// disk, Kernel and Initrd boot it.
type BuilderImage struct{ Root, Kernel, Initrd, Rev string }

// builderInputs is all a builder's root is made of.
type builderInputs struct {
	Base          string
	Kernel        kernelPin
	Script        string
	Packages      []string
	InitrdModules []string
	Modules       []string
	Files         []builderFile
}

func currentBuilderInputs() builderInputs {
	return builderInputs{
		Base:          builderBase,
		Kernel:        builderKernels[runtime.GOARCH],
		Script:        bootstrapScript,
		Packages:      builderPackages,
		InitrdModules: builderInitrdModules,
		Modules:       bootstrapModules,
		Files:         builderFiles(),
	}
}

func (in builderInputs) rev() string {
	h := sha256.New()
	fmt.Fprintf(h, "base %q\nkernel %q %q\nscript %q\npackages %q\ninitrd %q\nmodules %q\n",
		in.Base, in.Kernel.URL, in.Kernel.SHA256, in.Script, in.Packages, in.InitrdModules, in.Modules)
	for _, f := range in.Files {
		fmt.Fprintf(h, "file %q %o %q\n", f.Path, f.Mode, f.Text)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// BuilderRev names the builder's recipe: sha256 of the pinned inputs, the
// scripts, the packages and the units, shortened.
func BuilderRev() string { return currentBuilderInputs().rev() }

// builderDir is vm/builder in CacheRoot, a dir per rev.
func builderDir() (cache, dir string, err error) {
	cache, err = CacheRoot()
	if err != nil {
		return "", "", err
	}
	return cache, filepath.Join(cache, "vm", "builder"), nil
}

// BootstrapLog is the console log of the last builder bootstrap (of any
// rev), whether it is there or not: in <cache>/vmchamp/vm/builder, beside
// the image dirs, so that it stays after a failed bootstrap (its work
// dir goes) for vmchamp logs --bootstrap.
func BootstrapLog() (string, error) {
	_, dir, err := builderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, bootstrapLogFile), nil
}

// BootstrapNetLog is the log of the last bootstrap's netd, beside
// BootstrapLog and for the same reason (vmchamp logs --bootstrap-net).
// Not netd.log: that is the builder VM's (BuilderNetLog).
func BootstrapNetLog() (string, error) {
	_, dir, err := builderDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, bootstrapNetLogFile), nil
}

// bootstrapLogFile is BootstrapLog's name, bootstrapNetLogFile
// BootstrapNetLog's; BootstrapLogCommand the command that shows the
// first, for errors.
const (
	bootstrapLogFile    = "bootstrap.log"
	bootstrapNetLogFile = "bootstrap-netd.log"
	BootstrapLogCommand = "vmchamp logs --bootstrap"
)

func builderImageIn(dir, rev string) BuilderImage {
	d := filepath.Join(dir, rev)
	return BuilderImage{Root: filepath.Join(d, "root.raw"), Kernel: filepath.Join(d, "vmlinuz"), Initrd: filepath.Join(d, "initrd"), Rev: rev}
}

// ready tells whether the image is all there, its root's sum recorded
// (sealBuilderRoot; checkBuilderRoot checks it).
func (b BuilderImage) ready() bool {
	for _, p := range []string{b.Root, b.Kernel, b.Initrd, filepath.Join(filepath.Dir(b.Root), builderSumFile)} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// EnsureBuilderImage returns the builder of BuilderRev, bootstrapping it
// first if the cache has none, or making it anew once it is older than
// builderMaxAge (not while a builder runs), then removes the images of
// other revs.
// Concurrent callers take turns (an flock).
func EnsureBuilderImage(ctx context.Context, log io.Writer) (BuilderImage, error) {
	pin := builderKernels[runtime.GOARCH]
	if pin.URL == "" {
		return BuilderImage{}, fmt.Errorf("builder: no kernel pinned for %s yet", runtime.GOARCH)
	}
	cache, dir, err := builderDir()
	if err != nil {
		return BuilderImage{}, err
	}
	rev := BuilderRev()
	img := builderImageIn(dir, rev)
	lock := filepath.Join(dir, "bootstrap.lock")
	unlock, err := LockFile(ctx, lock, func(ahead int) {
		ui.Sub(log, "another vmchamp%s is bootstrapping the builder, waiting for it%s", HolderText(lock), AheadText(ahead))
	})
	if err != nil {
		return BuilderImage{}, err
	}
	defer unlock()
	running, alive := qbuilderAlive()
	if img.ready() {
		// Each boot runs on an overlay (VM-F6): the root is as the
		// bootstrap made it, or it is made anew.
		if err := checkBuilderRoot(img); err != nil {
			ui.Sub(log, "builder %s: %v; making it anew", rev, err)
			os.RemoveAll(filepath.Dir(img.Root))
		}
	}
	if !img.ready() {
		if err := bootstrapBuilder(ctx, log, cache, dir, rev, pin); err != nil {
			return BuilderImage{}, fmt.Errorf("builder bootstrap: %w", err)
		}
	} else if built, due := builderDue(img, time.Now()); due && !alive {
		// Same rev, same recipe: fresh Debian packages only. The old
		// image stays until the new one is done; if it fails, it is
		// used once more and tried again a day later.
		ui.Sub(log, "builder %s: built %s, making it anew for fresh packages (takes a few minutes)", rev, ui.Ago(built))
		if err := bootstrapBuilder(ctx, log, cache, dir, rev, pin); err != nil {
			if ctx.Err() != nil {
				return BuilderImage{}, ctx.Err()
			}
			os.WriteFile(filepath.Join(dir, rev, builderTriedFile), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
			ui.Sub(log, "builder %s: making it anew failed, using the one built %s: %v", rev, ui.Ago(built), err)
		}
	}
	if alive && running == "" {
		return img, nil // of an unknown rev: keep them all
	}
	if freed := pruneBuilderRevs(dir, rev, running); freed > 0 {
		ui.Sub(log, "removed the older builder images (%s)", ui.Bytes(freed))
	}
	return img, nil
}

// builderMaxAge is how old a builder image gets before the builder's next
// boot makes it anew. BuilderRev names the recipe (pinned base, kernel,
// scripts, package names), not the packages apt installed: those come
// from Debian stable with its security updates as of the bootstrap, so
// an image of the same rev is made again after a while, as the bases are
// (baseMaxAge).
const builderMaxAge = 14 * 24 * time.Hour

// builderRetry is how long after a failed renewal (offline, say) the next
// one is tried.
const builderRetry = 24 * time.Hour

// The files of an image dir besides its disks: when it was built (RFC
// 3339), when renewing it last failed.
const (
	builderBuiltFile = "built"
	builderTriedFile = "renew-failed"
)

// builderDue tells when img was built (its built file; else, of an
// image without one, when its kernel was written) and whether it is to
// be made anew: older than builderMaxAge, and no renewal failed within
// builderRetry.
func builderDue(img BuilderImage, now time.Time) (built time.Time, due bool) {
	d := filepath.Dir(img.Root)
	if b, err := os.ReadFile(filepath.Join(d, builderBuiltFile)); err == nil {
		built, err = time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
		if err != nil {
			built = time.Time{}
		}
	}
	if built.IsZero() {
		fi, err := os.Stat(img.Kernel)
		if err != nil {
			return built, false
		}
		built = fi.ModTime()
	}
	if now.Sub(built) <= builderMaxAge {
		return built, false
	}
	if b, err := os.ReadFile(filepath.Join(d, builderTriedFile)); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil && now.Sub(t) < builderRetry {
			return built, false
		}
	}
	return built, true
}

// pruneBuilderRevs removes the image dirs in dir of revs other than keep
// and running ("": none runs), their leftover .tmp dirs and their locks,
// under the bootstrap lock; a rev only while nobody uses it: a vmchamp of
// that rev holds its lock (useBuilderRev) from StartQBuilder on, also
// while it waits for the builder another rev runs. Else two vmchamp
// binaries of different revs (an update, a dev build) would remove each
// other's image whenever they take turns, and bootstrap it anew each
// time. It returns what they took.
func pruneBuilderRevs(dir, keep, running string) (freed int64) {
	entries, _ := os.ReadDir(dir)
	revs := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		r := strings.TrimSuffix(strings.TrimSuffix(name, ".tmp"), ".lock")
		if isHexID(r) && e.IsDir() != strings.HasSuffix(name, ".lock") {
			revs[r] = true
		}
	}
	for r := range revs {
		if r == keep || r == running {
			continue
		}
		release, ok := tryLockVersion(dir, r)
		if !ok {
			continue // in use
		}
		for _, p := range []string{filepath.Join(dir, r), filepath.Join(dir, r+".tmp")} {
			n := treeUsage(p)
			if err := os.RemoveAll(p); err == nil {
				freed += n
			}
		}
		// Held: one who opened it meanwhile finds it gone once it has
		// it, and takes the new one (lockVersion).
		os.Remove(filepath.Join(dir, r+".lock"))
		release()
	}
	return freed
}

// useBuilderRev holds the lock of the builder image rev in dir shared,
// so that no other vmchamp's pruneBuilderRevs removes it, until release.
func useBuilderRev(dir, rev string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return lockVersion(dir, rev)
}

// bootstrapBuilder makes <dir>/<rev> in <dir>/<rev>.tmp and renames it.
func bootstrapBuilder(ctx context.Context, log io.Writer, cache, dir, rev string, pin kernelPin) error {
	t0 := time.Now()
	work := filepath.Join(dir, rev+".tmp")
	os.RemoveAll(work)
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(work)

	ui.Sub(log, "builder %s: pulling %s", rev, builderBase)
	layers := filepath.Join(work, "layers")
	img, err := PullImage(ctx, builderBase, layers)
	if err != nil {
		return err
	}
	ui.Sub(log, "builder %s: downloading %s", rev, path.Base(pin.URL))
	deb, err := DownloadPinned(ctx, pin.URL, pin.SHA256, filepath.Join(cache, "vm", "kernel"))
	if err != nil {
		return err
	}
	defer deb.Close()
	k, err := ExtractKernel(deb, work, bootstrapModules)
	if err != nil {
		return err
	}
	mods, err := debModules(deb, k)
	if err != nil {
		return err
	}
	self, err := initBinary()
	if err != nil {
		return err
	}
	initrd := filepath.Join(work, "bootstrap.cpio")
	f, err := os.Create(initrd)
	if err != nil {
		return err
	}
	err = writeBootstrapInitramfs(f, func() (io.ReadCloser, error) { return Flatten(img), nil }, k.Version, mods, deb, self)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("initramfs: %w", err)
	}
	os.RemoveAll(layers) // all in the initramfs now

	root, out := filepath.Join(work, "root.raw"), filepath.Join(work, "out.raw")
	for _, d := range []struct {
		p    string
		size int64
	}{{root, bootstrapRootGiB << 30}, {out, bootstrapOutMiB << 20}} {
		if err := sparseFile(d.p, d.size); err != nil {
			return err
		}
	}
	ui.Sub(log, "builder %s: installing Debian in the bootstrap VM", rev)
	// Under the bootstrap lock: one bootstrap at a time writes them, anew.
	console, netdLog := filepath.Join(dir, bootstrapLogFile), filepath.Join(dir, bootstrapNetLogFile)
	for _, f := range []string{console, netdLog} {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := runBootstrapVM(ctx, log, k.Vmlinuz, initrd, root, out, console, netdLog); err != nil {
		return err
	}
	if err := extractBoot(out, k.Version, work); err != nil {
		return fmt.Errorf("%w (the whole log: %s)", err, BootstrapLogCommand)
	}
	for _, p := range []string{out, initrd, k.Vmlinuz} {
		os.Remove(p)
	}
	if err := os.WriteFile(filepath.Join(work, builderBuiltFile), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		return err
	}
	if err := sealBuilderRoot(work); err != nil {
		return err
	}
	final := filepath.Join(dir, rev)
	os.RemoveAll(final)
	if err := os.Rename(work, final); err != nil {
		return err
	}
	ui.Sub(log, "builder %s: done in %s", rev, time.Since(t0).Round(time.Second))
	return nil
}

func sparseFile(p string, size int64) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// initBinary is this vmchamp, to be the initramfs's /init: it must be
// static (CGO_ENABLED=0), as the rootfs has another libc or none.
func initBinary() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := staticELF(p); err != nil {
		return "", fmt.Errorf("init binary %w", err)
	}
	return p, nil
}

// staticELF checks that p is an ELF binary without an interpreter
// (static, CGO_ENABLED=0).
func staticELF(p string) error {
	f, err := elf.Open(p)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	defer f.Close()
	for _, pr := range f.Progs {
		if pr.Type == elf.PT_INTERP {
			return fmt.Errorf("%s is dynamically linked (build it with CGO_ENABLED=0)", p)
		}
	}
	return nil
}

// initModule is a module file as the .deb has it (".ko.xz"): Init loads
// it with MODULE_INIT_COMPRESSED_FILE.
type initModule struct {
	File string // base name
	Data []byte
}

// debModules reads k.Modules' files from the .deb as they are, in k's
// load order.
func debModules(deb *os.File, k *Kernel) ([]initModule, error) {
	idx := map[string]int{}
	for i, m := range k.Modules {
		idx[m.Path] = i
	}
	mods := make([]initModule, len(k.Modules))
	d, err := DebFiles(deb)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	for {
		h, err := d.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		rel, ok := strings.CutPrefix(debName(h.Name), k.ModuleDir+"/")
		if !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		if i, ok := idx[UncompressedModPath(rel)]; ok {
			b, err := io.ReadAll(d)
			if err != nil {
				return nil, err
			}
			mods[i] = initModule{path.Base(rel), b}
		}
	}
	for i, m := range mods {
		if m.Data == nil {
			return nil, fmt.Errorf("%s: no %s", deb.Name(), k.Modules[i].Path)
		}
	}
	return mods, nil
}

// bootstrapSkip are rootfs entries the initramfs must not have: an
// engine's leftovers, and an empty dev/console (a regular file) that
// would hide the device.
var bootstrapSkip = []string{".dockerenv", "dev/console", "init"}

// writeBootstrapInitramfs writes the bootstrap's newc initramfs, not
// compressed (it is read once, from the cache's disk): the rootfs, a
// dev/console device, the modules and their order, the kernel .deb and
// its version, bootstrapScript, builderFiles under builderStage, and
// initPath as /init.
func writeBootstrapInitramfs(w io.Writer, rootfs func() (io.ReadCloser, error), version string, mods []initModule, deb *os.File, initPath string) error {
	c := NewCpioWriter(w)
	if err := c.AddTarExcept(rootfs, func(n string) bool { return slices.Contains(bootstrapSkip, n) }); err != nil {
		return err
	}
	if err := c.WriteTar(&tar.Header{Name: "dev/console", Typeflag: tar.TypeChar, Mode: 0o600, Devmajor: 5, Devminor: 1}, nil, 1); err != nil {
		return err
	}
	var order strings.Builder
	modDir := path.Dir(initModuleOrder)
	for _, m := range mods {
		if err := c.AddFile(modDir+"/"+m.File, 0o644, m.Data); err != nil {
			return err
		}
		order.WriteString(modDir + "/" + m.File + "\n")
	}
	if err := c.AddFile(initModuleOrder, 0o644, []byte(order.String())); err != nil {
		return err
	}
	if err := cpioAddFile(c, bootstrapKernelDeb, 0o644, deb); err != nil {
		return err
	}
	if err := c.AddFile(bootstrapKernelVer, 0o644, []byte(version+"\n")); err != nil {
		return err
	}
	if err := c.AddFile(initScript, 0o755, []byte(bootstrapScript)); err != nil {
		return err
	}
	for _, f := range builderFiles() {
		if err := c.AddFile(builderStage+f.Path, f.Mode, []byte(f.Text)); err != nil {
			return err
		}
	}
	if err := cpioAddPath(c, "/init", 0o755, initPath); err != nil {
		return err
	}
	return c.Close()
}

// cpioAddPath writes the host file src as name.
func cpioAddPath(c *CpioWriter, name string, mode fs.FileMode, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return cpioAddFile(c, name, mode, f)
}

// cpioAddFile writes the open file f, from its start, as name.
func cpioAddFile(c *CpioWriter, name string, mode fs.FileMode, f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return c.WriteTar(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: int64(mode.Perm()), Size: fi.Size(), ModTime: fi.ModTime()}, io.NewSectionReader(f, 0, fi.Size()), 1)
}

// bootstrapCmdline is the bootstrap VM's kernel command line, on netd's
// network w.
func bootstrapCmdline(w netd.Network) (string, error) {
	return KernelCmdline("console=ttyS0 rdinit=/init", map[string]string{
		cmdlineIP:  netip.PrefixFrom(w.Guest(), w.Subnet.Bits()).String(),
		cmdlineGW:  w.Gateway().String(),
		cmdlineDNS: w.Gateway().String(),
	})
}

// runBootstrapVM boots the bootstrap with netd (internet only) in
// process, its log netdLog, waits for it to power off and checks the
// script's rc on the console. The script's progress lines go to log.
func runBootstrapVM(ctx context.Context, log io.Writer, kernel, initrd, root, out, console, netdLog string) error {
	rdir, err := vmRuntimeDir(bootstrapName)
	if err != nil {
		return err
	}
	vmCleanup(rdir)
	if rdir, err = vmRuntimeDir(bootstrapName); err != nil {
		return err
	}
	defer vmCleanup(rdir)

	nlog, err := os.Create(netdLog)
	if err != nil {
		return err
	}
	w := &netLog{f: nlog}
	defer w.Close()
	logrusTo(w)
	gnet := guestNetwork(netd.Network{})
	n, err := netd.New(netd.Config{Policy: egress.Internet(), Network: gnet, Log: func(s string) {
		fmt.Fprintf(w, "%s %s\n", time.Now().Format(time.RFC3339), s)
	}})
	if err != nil {
		return err
	}
	defer n.Close()
	sock := filepath.Join(rdir, "net.sock")
	nctx, stop := context.WithCancel(ctx)
	defer stop()
	go n.ListenAndServe(nctx, sock)
	if err := waitFor(ctx, 5*time.Second, nil, func() bool { return isSocket(sock) }); err != nil {
		return fmt.Errorf("netd: %w", err)
	}

	cmdline, err := bootstrapCmdline(gnet)
	if err != nil {
		return err
	}
	spec := VMSpec{
		Name: bootstrapName, CPUs: min(4, runtime.NumCPU()), MemMiB: bootstrapMemMiB,
		Kernel: kernel, Initrd: initrd, Cmdline: cmdline,
		Disks:      []VMDisk{{Path: root, Serial: "vmchamp-root"}, {Path: out, Serial: "vmchamp-out"}},
		NetSocket:  sock,
		RuntimeDir: rdir, ConsoleLog: console,
	}
	pid, err := vmStart(ctx, spec)
	if err != nil {
		return err
	}
	if p, ok := openProc(pid, "qemu", rdir); ok {
		defer p.close()
		tail := &consoleTail{path: console}
		end := time.Now().Add(bootstrapTimeout)
		for !p.wait(time.Second) {
			tail.progress(log)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if time.Now().After(end) {
				return fmt.Errorf("the bootstrap VM still runs after %s (its log: %s)", bootstrapTimeout, BootstrapLogCommand)
			}
		}
		tail.progress(log)
	}
	b, err := os.ReadFile(console)
	if err != nil {
		return err
	}
	rc, ok := bootstrapResult(out, b)
	switch {
	case !ok:
		return fmt.Errorf("the bootstrap VM ended without a result%s", consoleEnd(b))
	case rc != 0:
		return fmt.Errorf("the bootstrap failed (rc %d)%s", rc, consoleEnd(b))
	}
	return nil
}

// bootstrapResult is the rc Init wrote to the end of the out disk
// (bootstrapRCRecord), else the one it printed last on the console.
func bootstrapResult(out string, console []byte) (int, bool) {
	if f, err := os.Open(out); err == nil {
		defer f.Close()
		b := make([]byte, bootstrapRCSize)
		if fi, err := f.Stat(); err == nil && fi.Size() >= bootstrapRCSize {
			if _, err := f.ReadAt(b, fi.Size()-bootstrapRCSize); err == nil {
				if rc, ok := parseBootstrapRCRecord(b); ok {
					return rc, true
				}
			}
		}
	}
	return bootstrapRC(console)
}

// kernelLine is a kernel message on the console, which may come in the
// middle of a line a program writes there.
var kernelLine = regexp.MustCompile(`\[ *\d+\.\d+\] [^\n]*\n`)

// bootstrapRC is the rc Init printed last on the console, also with
// kernel messages (the poweroff's) in the middle of it.
func bootstrapRC(console []byte) (int, bool) {
	console = kernelLine.ReplaceAll(console, nil)
	i := bytes.LastIndex(console, []byte(bootstrapRCPrefix))
	if i < 0 {
		return 0, false
	}
	s := console[i+len(bootstrapRCPrefix):]
	j := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	rc, err := strconv.Atoi(string(s[:j]))
	return rc, err == nil
}

// consoleEnd is the console's last lines, for an error.
func consoleEnd(b []byte) string {
	ls := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(ls) > 15 {
		ls = ls[len(ls)-15:]
	}
	for i, l := range ls {
		ls[i] = ui.Clean(l)
	}
	return fmt.Sprintf("; the whole log: %s; its last lines:\n%s", BootstrapLogCommand, strings.Join(ls, "\n"))
}

// consoleTail passes the script's progress lines ("[bootstrap …") from
// the growing console log to log, and a warning when apt downloads slowly
// (dlMeter, by its Get and Fetched lines).
type consoleTail struct {
	path    string
	off     int64
	partial []byte
	dl      *dlMeter
}

// kernelPrefix starts a kernel message on the console.
var kernelPrefix = regexp.MustCompile(`^\[ *\d+\.\d+\] `)

func (t *consoleTail) progress(log io.Writer) {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.NewSectionReader(f, t.off, 1<<30))
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	t.off += int64(len(b))
	b = append(t.partial, b...)
	i := bytes.LastIndexByte(b, '\n')
	if i < 0 {
		t.partial = b
		return
	}
	t.partial = append([]byte(nil), b[i+1:]...)
	if t.dl == nil {
		t.dl = newDLMeter("the builder's bootstrap")
	}
	for _, l := range strings.Split(string(b[:i]), "\n") {
		if j := strings.Index(l, "[bootstrap "); j >= 0 {
			ui.Sub(log, "%s", bootstrapLine(l[j:]))
			continue
		}
		if l = strings.TrimRight(l, "\r"); kernelPrefix.MatchString(l) {
			continue
		}
		if w := t.dl.line(l); w != "" {
			ui.WarnTo(log, "%s", w)
		}
	}
}

// bootstrapLine is a progress line of the script, "[bootstrap 56s] packages
// installed", as "bootstrap VM: packages installed": on a terminal it is
// the detail next to the command's clock, which ticks; the script's
// seconds there would stand still until its next line (the first one
// shows "0s" while apt installs for a minute).
func bootstrapLine(l string) string {
	if _, msg, ok := strings.Cut(l, "] "); ok {
		l = msg
	} else {
		l = strings.TrimPrefix(l, "[bootstrap ")
	}
	return "bootstrap VM: " + ui.Clean(l)
}

// extractBoot copies vmlinuz-<version> and initrd.img-<version> from the
// tar on the out disk to dir/vmlinuz and dir/initrd.
func extractBoot(out, version, dir string) error {
	f, err := os.Open(out)
	if err != nil {
		return err
	}
	defer f.Close()
	want := map[string]string{"vmlinuz-" + version: "vmlinuz", "initrd.img-" + version: "initrd"}
	tr := tar.NewReader(f)
	for len(want) > 0 {
		h, err := tr.Next()
		if err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("out disk: %w", err)
		}
		dst, ok := want[path.Clean(h.Name)]
		if !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		if err := fsutil.WriteFrom(filepath.Join(dir, dst), tr, 0o644); err != nil {
			return err
		}
		delete(want, path.Clean(h.Name))
	}
	if len(want) > 0 {
		var miss []string
		for k := range want {
			miss = append(miss, k)
		}
		slices.Sort(miss)
		return fmt.Errorf("out disk: no %s", strings.Join(miss, ", "))
	}
	return nil
}
