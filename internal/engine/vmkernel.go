package engine

// The kernel of a vm machine after an update in it. The guest prepares its
// newest installed kernel and an initramfs in /boot/vmchamp (plan's
// vm-kernel); the host takes both over root's ssh while the machine runs
// (TakeKernel) and boots them at the next start (vmBootKernel), which falls
// back to the kernel that worked. QEMU keeps the kernel it was started with
// for its whole life, a reboot inside included.
//
// The guest is not trusted: what it sends is a line checked strictly and as
// many bytes as that line says, bounded, written under names of ours. What
// the host reads of a kernel is its header (checkKernel).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

const (
	vmKernelsFile = "kernel.json"
	// vmKernelDir starts the name of a taken kernel's dir in the machine
	// dir, vmKernelTmp the one a transfer writes to.
	vmKernelDir = "kernel-"
	vmKernelTmp = ".kernel-"
	// vmKernelConsole is the console of the last boot a taken kernel failed.
	vmKernelConsole = "console.kernel.log"
)

// Bounds of what a guest may send (Fedora's generic initramfs: 40 MiB).
const (
	maxGuestKernel = 128 << 20
	maxGuestInitrd = 256 << 20
)

// kernelAskTimeout bounds the question for the guest's kernel,
// kernelTakeTimeout the transfer.
const (
	kernelAskTimeout  = 10 * time.Second
	kernelTakeTimeout = 2 * time.Minute
)

// guestKernel is what the guest says it has prepared.
type guestKernel struct {
	Release                string // uname -r's
	Made                   int64  // when, so one made again is another
	KernelSize, InitrdSize int64
	KernelSum, InitrdSum   string // sha256
}

// releaseRE is a kernel release: it goes to the terminal and into paths.
var releaseRE = regexp.MustCompile(`^[0-9][0-9A-Za-z._+~-]{0,99}$`)

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// parseGuestKernel reads vm-kernel --id's line:
// "1 RELEASE MADE KERNELSIZE KERNELSUM INITRDSIZE INITRDSUM".
func parseGuestKernel(line string) (guestKernel, error) {
	bad := func(what string) (guestKernel, error) {
		return guestKernel{}, fmt.Errorf("the machine's kernel: %s in %.200q", what, line)
	}
	f := strings.Split(line, " ")
	if len(f) != 7 || f[0] != "1" {
		return bad("no such format")
	}
	g := guestKernel{Release: f[1], KernelSum: f[4], InitrdSum: f[6]}
	if !releaseRE.MatchString(g.Release) || strings.Contains(g.Release, "..") {
		return bad("a bad release")
	}
	if !sha256RE.MatchString(g.KernelSum) || !sha256RE.MatchString(g.InitrdSum) {
		return bad("a bad checksum")
	}
	for _, n := range []struct {
		to  *int64
		s   string
		max int64
	}{{&g.Made, f[2], 1 << 40}, {&g.KernelSize, f[3], maxGuestKernel}, {&g.InitrdSize, f[5], maxGuestInitrd}} {
		v, err := strconv.ParseInt(n.s, 10, 64)
		if err != nil || v < 1 {
			return bad("a bad number")
		}
		if v > n.max {
			return bad("too big a file")
		}
		*n.to = v
	}
	return g, nil
}

// vmKernels is a machine's kernel.json; without one it boots the vmlinuz and
// initrd it was made with, which always stay.
type vmKernels struct {
	Now  *vmKernel `json:"now,omitempty"`  // got to a login, nil the one it was made with
	Next *vmKernel `json:"next,omitempty"` // for the next start
	// Failed is a Next that got to no login where Now did, or a kernel
	// checkKernel refused.
	Failed *vmKernel `json:"failed,omitempty"`
}

// vmKernel is a kernel taken from the guest.
type vmKernel struct {
	Dir     string `json:"dir,omitempty"` // in the machine dir; "" if Failed
	Release string `json:"release"`
	Sum     string `json:"sum"` // guestKernel.KernelSum
	Made    int64  `json:"made"`
	Refused string `json:"refused,omitempty"` // why, if Failed without a boot
	// Tries counts boots of a Next that were cut off (Ctrl+C, a host that
	// went down): their end is not known.
	Tries int `json:"tries,omitempty"`
	// Late: a boot of this Next ran out of time, which a busy host does to a
	// good kernel too. It gets one more start.
	Late bool `json:"late,omitempty"`
}

// is tells whether k is the kernel g, made at the same time.
func (k *vmKernel) is(g guestKernel) bool {
	return k != nil && k.Sum == g.KernelSum && k.Made == g.Made
}

// files are k's kernel and initrd in the machine dir dir, if they are there.
func (k *vmKernel) files(dir string) (kernel, initrd string, ok bool) {
	if k == nil || !strings.HasPrefix(k.Dir, vmKernelDir) || strings.ContainsAny(k.Dir, "/\x00") {
		return "", "", false
	}
	kernel, initrd = filepath.Join(dir, k.Dir, vmKernelFile), filepath.Join(dir, k.Dir, vmInitrdFile)
	for _, p := range []string{kernel, initrd} {
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return "", "", false
		}
	}
	return kernel, initrd, true
}

// loadVMKernels: a file that is missing or unreadable is none, as the
// machine has the kernel it was made with.
func loadVMKernels(dir string) vmKernels {
	var k vmKernels
	b, err := os.ReadFile(filepath.Join(dir, vmKernelsFile))
	if err != nil || json.Unmarshal(b, &k) != nil {
		return vmKernels{}
	}
	return k
}

// save writes k and removes the dirs it does not name. The caller holds the
// machine lock.
func (k vmKernels) save(dir string) error {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFile(filepath.Join(dir, vmKernelsFile), append(b, '\n'), 0o600); err != nil {
		return err
	}
	k.prune(dir)
	return nil
}

func (k vmKernels) prune(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || !strings.HasPrefix(n, vmKernelDir) && !strings.HasPrefix(n, vmKernelTmp) ||
			k.Now != nil && k.Now.Dir == n || k.Next != nil && k.Next.Dir == n {
			continue
		}
		os.RemoveAll(filepath.Join(dir, n))
	}
}

// now are the kernel and initrd that got to a login last.
func (k vmKernels) now(dir string) (kernel, initrd string) {
	if kernel, initrd, ok := k.Now.files(dir); ok {
		return kernel, initrd
	}
	return filepath.Join(dir, vmKernelFile), filepath.Join(dir, vmInitrdFile)
}

// KernelInfo is what status and start say of a vm's kernel; "" unknown or none.
type KernelInfo struct {
	Now     string // the release it runs, or ran last
	Next    string // the one of its next start
	Late    bool   // Next ran out of time once
	Failed  string // one that got to no login or was refused
	Refused string // why, if refused
	Console string // else that boot's console
}

// KernelOf is m's KernelInfo, from the host's files alone.
func KernelOf(m *Machine) KernelInfo {
	if m == nil || m.Backend != BackendVM {
		return KernelInfo{}
	}
	dir, err := vmDir(m.Name)
	if err != nil {
		return KernelInfo{}
	}
	s, err := loadVMState(dir)
	if err != nil || s == nil {
		return KernelInfo{}
	}
	k := loadVMKernels(dir)
	var i KernelInfo
	if _, _, ok := k.Now.files(dir); ok {
		i.Now = k.Now.Release
	} else {
		i.Now = kernelRelease(filepath.Join(dir, vmKernelFile), MachineArch(s.Arch))
	}
	if _, _, ok := k.Next.files(dir); ok {
		i.Next, i.Late = k.Next.Release, k.Next.Late
	}
	if k.Failed != nil {
		i.Failed, i.Refused = k.Failed.Release, k.Failed.Refused
		if i.Refused == "" {
			i.Console = filepath.Join(dir, vmKernelConsole)
		}
	}
	return i
}

// kernelFailure is a boot that failed where its kernel may be to blame: the
// hypervisor did not start or no login came.
type kernelFailure struct{ error }

func (e kernelFailure) Unwrap() error { return e.error }

// maxKernelTries is how many cut off boots a waiting kernel gets.
const maxKernelTries = 2

// bootVM is vmBoot; a var for tests.
var bootVM = vmBoot

// vmBootKernel boots s with the kernel that waits for this start, if there is
// one, else with the one that worked. A waiting kernel that gets to a login
// becomes the one that worked. With one that does not, the same call boots
// the one that worked, and it is given up for good: at once if the vm ended
// (a panic), the second time if it only ran out of time (Late); if that one fails as well, the
// kernel is not to blame and goes on waiting. One whose boots were cut off
// maxKernelTries times is given up too: it may be the reason.
func vmBootKernel(ctx context.Context, log io.Writer, dir string, s *vmState) error {
	k := loadVMKernels(dir)
	kernel, initrd, ok := k.Next.files(dir)
	if ok && k.Next.Tries >= maxKernelTries {
		failed := *k.Next
		failed.Dir, failed.Refused = "", fmt.Sprintf("%d starts with it were cut off", failed.Tries)
		k.Next, k.Failed, ok = nil, &failed, false
		if err := k.save(dir); err != nil {
			return err
		}
	}
	if !ok {
		s.kernel, s.initrd = k.now(dir)
		return bootVM(ctx, dir, s)
	}
	k.Next.Tries++
	if err := k.save(dir); err != nil {
		return err
	}
	next := *k.Next
	next.Tries = 0
	s.kernel, s.initrd = kernel, initrd
	err := bootVM(ctx, dir, s)
	if err == nil {
		next.Late = false
		k.Now, k.Next, k.Failed = &next, nil, nil
		if err := k.save(dir); err != nil {
			// It runs; the next start takes it for new once more.
			ui.Sub(log, "recording the kernel %s: %v", next.Release, err)
		}
		return nil
	}
	if ctx.Err() != nil {
		return err
	}
	// It did not count: k.Next is as it was, should the rest fail.
	k.Next = &next
	if serr := k.save(dir); serr != nil {
		return errors.Join(err, serr)
	}
	if _, ok := errors.AsType[kernelFailure](err); !ok {
		return err
	}
	ui.Sub(log, "the kernel %s got to no login, taking the last one that did: %v", next.Release, err)
	// The next boot writes the console anew.
	os.Rename(filepath.Join(dir, vmConsoleFile), filepath.Join(dir, vmKernelConsole))
	s.kernel, s.initrd = k.now(dir)
	if err := bootVM(ctx, dir, s); err != nil {
		return err
	}
	if _, late := errors.AsType[lateLogin](err); late && !next.Late {
		next.Late = true // k.Next is &next
	} else {
		failed := next
		failed.Dir, failed.Late = "", false
		k.Next, k.Failed = nil, &failed
	}
	if err := k.save(dir); err != nil {
		ui.Sub(log, "recording how the kernel %s did: %v", next.Release, err)
	}
	return nil
}

// KernelTaker is a backend whose machines boot a kernel of their own that an
// update inside changes.
type KernelTaker interface {
	// TakeKernel takes the newest kernel installed in the running machine
	// name for its next start and returns its release, "" if there is
	// nothing new. The caller holds the machine lock.
	TakeKernel(ctx context.Context, name string) (release string, err error)
	// KernelNews tells, without the lock, whether TakeKernel has something
	// to do.
	KernelNews(ctx context.Context, name string) (bool, error)
}

// guestKernelOf asks the machine of s for its newest kernel; ok is false if
// it has none prepared.
func guestKernelOf(ctx context.Context, t *SSHTarget) (g guestKernel, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, kernelAskTimeout)
	defer cancel()
	out := HeadBuffer{Max: 1 << 10} // the machine's: may not end
	cmd := []string{"sh", "-c", "[ ! -x " + plan.VMKernelPath + " ] || exec " + plan.VMKernelPath + " --id"}
	if err := SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: cmd, Stdout: &out, Stderr: io.Discard}}); err != nil {
		return g, false, err
	}
	line := strings.TrimSpace(out.String())
	if line == "" {
		return g, false, nil
	}
	g, err = parseGuestKernel(line)
	return g, err == nil, err
}

// wants tells what to do about the guest's kernel g: take it, or drop the
// one that waits because the guest went back to the one that runs.
func (k vmKernels) wants(dir, arch string, g guestKernel) (take, drop bool) {
	if _, _, ok := k.Next.files(dir); ok && k.Next.is(g) || k.Failed.is(g) {
		return false, false
	}
	same := false
	if _, _, ok := k.Now.files(dir); ok {
		same = k.Now.Sum == g.KernelSum
	} else {
		kernel, _ := k.now(dir)
		sum, err := fileSum(kernel)
		// arm64's was unpacked here (unpackArm64Kernel).
		same = err == nil && sum == g.KernelSum || arch == "arm64" && kernelRelease(kernel, arch) == g.Release
	}
	return !same, same && k.Next != nil
}

// kernelMachine is the running machine name, for the two below.
func kernelMachine(ctx context.Context, name string) (dir string, s *vmState, t *SSHTarget, err error) {
	m, s, err := vmMachine(ctx, name)
	if err != nil {
		return "", nil, nil, err
	}
	if m == nil || !m.Running() || m.VsockDown || m.NetdDown {
		return "", nil, nil, fmt.Errorf("vm %s: not running, or not to be reached", name)
	}
	if dir, err = vmDir(name); err != nil {
		return "", nil, nil, err
	}
	t, err = targetOf(s)
	return dir, s, t, err
}

func (VMBackend) KernelNews(ctx context.Context, name string) (bool, error) {
	dir, s, t, err := kernelMachine(ctx, name)
	if err != nil {
		return false, err
	}
	g, ok, err := guestKernelOf(ctx, t)
	if err != nil || !ok {
		return false, err
	}
	take, drop := loadVMKernels(dir).wants(dir, MachineArch(s.Arch), g)
	return take || drop, nil
}

func (VMBackend) TakeKernel(ctx context.Context, name string) (string, error) {
	dir, s, t, err := kernelMachine(ctx, name)
	if err != nil {
		return "", err
	}
	g, ok, err := guestKernelOf(ctx, t)
	if err != nil || !ok {
		return "", err
	}
	k := loadVMKernels(dir)
	arch := MachineArch(s.Arch)
	take, drop := k.wants(dir, arch, g)
	if drop {
		k.Next = nil
		return "", k.save(dir)
	}
	if !take {
		return "", nil
	}
	k.prune(dir)
	send := func(ctx context.Context, w io.Writer) error {
		return SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{plan.VMKernelPath, "--send"}, Stdout: w, Stderr: io.Discard}})
	}
	next, err := receiveKernel(ctx, dir, arch, g, send)
	if re, ok := errors.AsType[refusedKernel](err); ok {
		// Not asked for again every time.
		k.Failed = &vmKernel{Release: g.Release, Sum: g.KernelSum, Made: g.Made, Refused: re.Error()}
		if serr := k.save(dir); serr != nil {
			return "", serr
		}
	}
	if err != nil {
		return "", fmt.Errorf("taking the kernel %s of %s: %w", g.Release, name, err)
	}
	k.Next = next
	if err := k.save(dir); err != nil {
		os.RemoveAll(filepath.Join(dir, next.Dir))
		return "", err
	}
	return next.Release, nil
}

// refusedKernel: all of it came, but it is no kernel to boot.
type refusedKernel struct{ error }

// receiveKernel writes what send streams, g's kernel and then its initrd, to
// a new dir in the machine dir dir. Until all of it is there and checked, it
// is in a dir nothing looks at; on an error nothing is left.
func receiveKernel(ctx context.Context, dir, arch string, g guestKernel, send func(context.Context, io.Writer) error) (*vmKernel, error) {
	tmp, err := os.MkdirTemp(dir, vmKernelTmp)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, kernelTakeTimeout)
	defer cancel()
	pr, pw := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := send(ctx, pw)
		pw.CloseWithError(err)
		sent <- err
	}()
	kernel, initrd := filepath.Join(tmp, vmKernelFile), filepath.Join(tmp, vmInitrdFile)
	err = receiveFile(pr, kernel, g.KernelSize, g.KernelSum)
	if err == nil {
		err = receiveFile(pr, initrd, g.InitrdSize, g.InitrdSum)
	}
	if err == nil {
		if n, rerr := io.ReadFull(pr, make([]byte, 1)); n > 0 {
			err = errors.New("the machine sent more than it said")
		} else if rerr != io.EOF {
			err = rerr
		}
	}
	if err != nil {
		cancel() // ends the remote side
	}
	pr.CloseWithError(err)
	<-sent
	if err != nil {
		return nil, err
	}
	if arch == "arm64" {
		if err := unpackArm64Kernel(kernel); err != nil {
			return nil, refusedKernel{err}
		}
	}
	if err := checkKernel(kernel, arch, g.Release); err != nil {
		return nil, refusedKernel{err}
	}
	for _, p := range []string{kernel, initrd, tmp} {
		if err := syncPath(p); err != nil {
			return nil, err
		}
	}
	k := &vmKernel{Dir: vmKernelDir + g.KernelSum[:12] + "-" + strconv.FormatInt(g.Made, 10), Release: g.Release, Sum: g.KernelSum, Made: g.Made}
	final := filepath.Join(dir, k.Dir)
	os.RemoveAll(final) // of a run that ended before it was recorded
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	return k, nil
}

// receiveFile writes the next size bytes of r to the new file path and
// compares their sum.
func receiveFile(r io.Reader, path string, size int64, sum string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	var h hash.Hash = sha256.New()
	n, err := io.CopyN(io.MultiWriter(f, h), r, size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == io.EOF {
		return fmt.Errorf("cut off: %d of %d bytes", n, size)
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return errors.New("not what the machine said it is (checksum)")
	}
	return nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkKernel checks that the file path is a kernel of the release, in the
// one format the hypervisor is to take it for. QEMU tries others by their
// magic numbers (x86: PVH and multiboot, whose loaders read ELF headers and
// have had bugs a guest could use; arm64: ELF, uImage, gzip and zboot): a kernel that says
// it is a bzImage, or a plain Image, never gets there.
func checkKernel(path, arch, release string) error {
	got, err := readRelease(path, arch)
	if err != nil {
		return err
	}
	if got != release {
		return fmt.Errorf("the kernel is %.100q, not %q", got, release)
	}
	return nil
}

// kernelRelease is the release of the kernel file path, "" if it does not say.
func kernelRelease(path, arch string) string {
	r, err := readRelease(path, arch)
	if err != nil || !releaseRE.MatchString(r) {
		return ""
	}
	return r
}

func readRelease(path, arch string) (string, error) {
	if arch == "arm64" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return imageRelease(b)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, bzSetupMax))
	if err != nil {
		return "", err
	}
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	return bzRelease(b, fi.Size())
}

// The x86 boot protocol's header (Documentation/arch/x86/boot.rst).
const (
	bzSetupSects  = 0x1f1
	bzMagicAt     = 0x202 // "HdrS"
	bzProtocolAt  = 0x206
	bzVersionAt   = 0x20e // the version string's offset - 0x200
	bzLoadFlags   = 0x211 // bit 0: LOADED_HIGH, a bzImage
	bzHeaderEnd   = 0x268
	bzProtocolMin = 0x020c // Linux 3.8
	// bzSetupMax is the most the real-mode part (setup_sects + 1) takes.
	bzSetupMax = 256 * 512
)

// bzRelease is the release in the start b of a bzImage of size bytes.
func bzRelease(b []byte, size int64) (string, error) {
	if len(b) < bzHeaderEnd || string(b[bzMagicAt:][:4]) != "HdrS" {
		return "", errors.New("no x86 kernel (bzImage)")
	}
	if p := binary.LittleEndian.Uint16(b[bzProtocolAt:]); p < bzProtocolMin || b[bzLoadFlags]&1 == 0 {
		return "", fmt.Errorf("a kernel of the boot protocol %#x, too old", p)
	}
	sects := int(b[bzSetupSects])
	if sects == 0 {
		sects = 4
	}
	setup := (sects + 1) * 512
	if int64(setup) >= size || setup > len(b) {
		return "", errors.New("the kernel is cut off in its setup")
	}
	at := int(binary.LittleEndian.Uint16(b[bzVersionAt:])) + 0x200
	if at >= setup {
		return "", errors.New("the kernel does not say its version")
	}
	v, _, ok := bytes.Cut(b[at:setup], []byte{0})
	if !ok {
		return "", errors.New("the kernel's version does not end")
	}
	r, _, _ := strings.Cut(string(v), " ")
	return r, nil
}

// imageRelease is the release in the plain arm64 Image b.
func imageRelease(b []byte) (string, error) {
	if len(b) < arm64ImageMagicAt+4 || string(b[arm64ImageMagicAt:][:4]) != arm64ImageMagic {
		return "", errors.New("no plain arm64 kernel (Image)")
	}
	// ELF, uImage, gzip, zboot: QEMU looks for these first.
	for _, m := range []string{"\x7fELF", "\x27\x05\x19\x56", "\x1f\x8b", zbootMagic} {
		if bytes.HasPrefix(b, []byte(m)) {
			return "", errors.New("no plain arm64 kernel (Image)")
		}
	}
	const banner = "Linux version "
	for rest := b; ; {
		i := bytes.Index(rest, []byte(banner))
		if i < 0 {
			return "", errors.New("the kernel does not say its version")
		}
		rest = rest[i+len(banner):]
		// The banner's format string ("%s") is there too.
		if r, _, ok := bytes.Cut(rest[:min(len(rest), 128)], []byte(" ")); ok && releaseRE.Match(r) {
			return string(r), nil
		}
	}
}
