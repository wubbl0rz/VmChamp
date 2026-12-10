package engine

// The vm backend's feature layers (plan's features.go): a dir in
// VMBasesDir, layer-<key>, with root.qcow2 (an overlay on its base
// disk's root.raw, read-only once made), the base's kernel and initrd,
// and layer.json. BuildVMLayer makes one by booting a VM of its own on
// the overlay (network internet, never a project's mode), running
// plan.LayerScript in it as root and shutting it down cleanly; machines
// then get overlays on the layer's root.qcow2 (CopyVMDisk). A layer
// stays while a machine is on it, or while its base is the recorded
// one and it is the newest of its prekey (the cache for the next
// project with these features); else
// PruneVMBases removes it, and its base with it once nothing else needs
// that.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// vmLayerPrefix starts the name of a layer's dir in VMBasesDir.
const vmLayerPrefix = "layer-"

// vmLayerFile is a layer dir's record.
const vmLayerFile = "layer.json"

// VMLayer is a layer's record (layer.json).
type VMLayer struct {
	Key    string `json:"key"`
	Prekey string `json:"prekey"`
	// Base is the base disk dir (Base.Disk) its root.qcow2 is on.
	Base     string            `json:"base"`
	Features []string          `json:"features"`
	Sources  map[string]string `json:"sources,omitempty"`
	// Target is its distro (plan.TargetText), to probe the sources
	// again on the host.
	Target string `json:"target"`
	Built  string `json:"built"` // RFC 3339
	// Owner is VMLayerOptions' Owner: a custom layer's file.
	Owner string `json:"owner,omitempty"`
}

// VMLayerName is the dir name of the layer key.
func VMLayerName(key string) string { return vmLayerPrefix + key }

// readVMLayer reads the record of the layer dir dir.
func readVMLayer(dir string) (*VMLayer, error) {
	b, err := os.ReadFile(filepath.Join(dir, vmLayerFile))
	if err != nil {
		return nil, err
	}
	var l VMLayer
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, vmLayerFile), err)
	}
	return &l, nil
}

// VMLayersOf are the complete layers of prekey, the newest first, with
// their files.
func VMLayersOf(prekey string) []VMLayerFiles {
	dir, err := VMBasesDir()
	if err != nil {
		return nil
	}
	ents, _ := os.ReadDir(dir)
	var ls []VMLayerFiles
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), vmLayerPrefix) {
			continue
		}
		d := filepath.Join(dir, e.Name())
		l, err := readVMLayer(d)
		if err != nil || l.Prekey != prekey || VMLayerName(l.Key) != e.Name() {
			continue
		}
		f := vmBaseFiles(d)
		if f.Format != FormatQcow2 || !f.complete() {
			continue
		}
		ls = append(ls, VMLayerFiles{Files: f, Layer: *l})
	}
	slices.SortFunc(ls, func(a, b VMLayerFiles) int { return strings.Compare(b.Layer.Built, a.Layer.Built) })
	return ls
}

// VMLayerFiles is a layer: its files, for CopyVMDisk, and its record.
type VMLayerFiles struct {
	Files VMBaseFiles
	Layer VMLayer
}

// VMLayerOptions are what BuildVMLayer makes a layer of.
type VMLayerOptions struct {
	Base     VMBaseFiles // the base disk
	BaseName string      // its dir's name (Base.Disk)
	Prekey   string      // plan.LayerPrekey
	Features []string
	User     string // the machine's user (the base's)
	Script   string // plan.LayerScript, run as root
	CPUs     int
	MemMiB   int
	// Log gets the output of the script, as it comes (verbose: the
	// user's terminal too).
	Log io.Writer
	// Spinner is the command's line (nil: none, or verbose): its detail
	// shows the stage and the script's last line of output, as a
	// build's (progress).
	Spinner *ui.Spinner
	// Fresh (start --recreate): a layer of its own, beside one of the
	// same sources (plan.FreshLayerKey), whose dir machines may be on.
	Fresh bool
	// What the script does, for its error ("": installing the
	// features).
	What string
	// Owner, if set, is a file whose removal makes the layer no cache
	// any more (a project's custom layer: its custom setup's file; see
	// PruneVMBases).
	Owner string
}

// vmLayerShutdown is how long a layer's VM may take to power off.
const vmLayerShutdown = 90 * time.Second

// BuildVMLayer makes the layer of o: an overlay on o.Base in a new dir,
// a VM of its own booted on it (network internet, the guest binary
// shared, no other mounts), o.Script run as root, the VM's own traces
// taken out (plan.LayerCleanup), a clean power-off (else the layer is
// not taken). The dir is named by plan.LayerKey of the sources the
// install took; one of that key made meanwhile is kept instead.
func BuildVMLayer(ctx context.Context, o VMLayerOptions) (VMLayerFiles, error) {
	dir, err := VMBasesDir()
	if err != nil {
		return VMLayerFiles{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return VMLayerFiles{}, err
	}
	tmp, err := os.MkdirTemp(dir, ".new-")
	if err != nil {
		return VMLayerFiles{}, err
	}
	defer os.RemoveAll(tmp)
	// While it is made: PruneVMBases keeps it.
	release, ok := holdDir(tmp)
	if !ok {
		return VMLayerFiles{}, fmt.Errorf("layer: cannot lock %s", tmp)
	}
	defer release()
	bsize, err := diskSize(o.Base.Root, o.Base.Format)
	if err != nil {
		return VMLayerFiles{}, err
	}
	// The base's size: its fs stays as it is (vmchamp-growfs finds
	// nothing to grow); a machine's overlay is larger.
	detail := func(d string) {
		if o.Spinner != nil {
			o.Spinner.Detail(d)
		}
	}
	detail("copying the base disk")
	if err := CopyVMDisk(o.Base, tmp, int((bsize+1<<30-1)>>30)); err != nil {
		return VMLayerFiles{}, err
	}
	name := ".layer-" + o.Prekey
	s := &vmState{
		Name: name, User: o.User, Base: o.BaseName, CPUs: max(o.CPUs, 2), MemMiB: max(o.MemMiB, 2048),
		DiskGiB: int(bsize >> 30), Network: NetInternet, Labels: map[string]string{},
		// The install's fsyncs (dpkg's, rpm's) cost much on an overlay,
		// for nothing: a layer is taken only from a clean power-off,
		// then synced (syncPath).
		noFlush: true,
	}
	run, err := vmRuntimeDir(name)
	if err != nil {
		return VMLayerFiles{}, err
	}
	// Its own throwaway host key, pinned for its boot (removed below).
	if err := setVMHostKey(tmp, s); err != nil {
		return VMLayerFiles{}, err
	}
	detail("booting the layer's VM")
	if err := vmBoot(ctx, tmp, s); err != nil {
		return VMLayerFiles{}, fmt.Errorf("booting the layer's VM: %w", err)
	}
	stopped := false
	defer func() {
		if !stopped {
			vmStopFailedBoot(ctx, run)
		}
	}()
	key, _, err := RootKey()
	if err != nil {
		return VMLayerFiles{}, err
	}
	t := vmTarget(s, key)
	defer t.Close()
	var out bytes.Buffer
	w := layerScriptOut(&out, o.Log, o.Spinner)
	detail("running the install")
	err = SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", o.Script}, Stdout: w, Stderr: w}})
	if err != nil {
		return VMLayerFiles{}, layerError(cmp.Or(o.What, "installing the features"), err, out.String())
	}
	info, err := plan.ParseLayerInfo(out.String())
	if err != nil {
		return VMLayerFiles{}, err
	}
	detail("cleaning the layer up")
	var clean bytes.Buffer
	if err := SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"sh", "-c", plan.LayerCleanup}, Stdout: &clean, Stderr: &clean}}); err != nil {
		return VMLayerFiles{}, fmt.Errorf("cleaning the layer up: %w\n%s", err, clean.String())
	}
	detail("powering the layer's VM off")
	if err := vmPoweroff(ctx, run, t); err != nil {
		return VMLayerFiles{}, err
	}
	stopped = true
	for _, f := range []string{vmStateFile, vmConsoleFile, vmNetdLog, vmHostKeyFile} {
		os.Remove(filepath.Join(tmp, f))
	}
	// QEMU wrote it out when it ended, without a flush (noFlush).
	if err := syncPath(filepath.Join(tmp, vmOverlayFile)); err != nil {
		return VMLayerFiles{}, err
	}
	l := VMLayer{
		Key: plan.LayerKey(o.Prekey, info.Sources), Prekey: o.Prekey, Base: o.BaseName, Features: o.Features,
		Sources: info.Sources, Target: plan.TargetText(info.OSRelease), Built: time.Now().UTC().Format(time.RFC3339),
		Owner: o.Owner,
	}
	if o.Fresh {
		l.Key = plan.FreshLayerKey(l.Key, l.Built)
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return VMLayerFiles{}, err
	}
	if err := os.WriteFile(filepath.Join(tmp, vmLayerFile), append(b, '\n'), 0o644); err != nil {
		return VMLayerFiles{}, err
	}
	// Read-only from now on: machines' overlays are on it.
	if err := os.Chmod(filepath.Join(tmp, vmOverlayFile), 0o444); err != nil {
		return VMLayerFiles{}, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return VMLayerFiles{}, err
	}
	final := filepath.Join(dir, VMLayerName(l.Key))
	if f := vmBaseFiles(final); f.complete() {
		// Made meanwhile (a lock of another prekey's sources): that one.
		if have, err := readVMLayer(final); err == nil {
			return VMLayerFiles{Files: f, Layer: *have}, nil
		}
	}
	os.RemoveAll(final) // incomplete
	if err := os.Rename(tmp, final); err != nil {
		return VMLayerFiles{}, err
	}
	// Its overlay names the dir it was made in: the base, not the tmp
	// dir, so the rename does not touch it.
	return VMLayerFiles{Files: vmBaseFiles(final), Layer: l}, nil
}

// vmPoweroff powers the VM of runtime dir run off from inside (ssh
// target t) and waits for qemu to end: a layer is taken only from a
// clean shutdown. If it does not end in time, it is stopped and that is
// an error.
func vmPoweroff(ctx context.Context, run string, t *SSHTarget) error {
	pid, ok := vmAlive(run)
	if !ok {
		return errors.New("the layer's VM ended before its power-off")
	}
	p, ok := openProc(pid, "qemu", run)
	if !ok {
		return errors.New("the layer's VM ended before its power-off")
	}
	defer p.close()
	// The session ends with the VM: its error says nothing.
	_ = SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"systemctl", "poweroff", "--no-block"}, Stdout: io.Discard, Stderr: io.Discard}})
	if p.wait(vmLayerShutdown) {
		vmCleanup(run)
		return nil
	}
	vmStop(context.Background(), run, 5*time.Second)
	return fmt.Errorf("the layer's VM did not power off within %s", vmLayerShutdown)
}

// syncPath flushes the file at p to the disk.
func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("syncing %s: %w", p, err)
	}
	return nil
}

// layerScriptOut is where the layer script's stdout and stderr go: out,
// log, and with sp its lines as sp's detail, as a build's RUN step's
// (progress). One writer for both: the session copies each in a
// goroutine of its own.
func layerScriptOut(out *bytes.Buffer, log io.Writer, sp *ui.Spinner) io.Writer {
	w := io.MultiWriter(out, cmpWriter(log))
	if sp != nil {
		w = io.MultiWriter(w, newProgress(sp, false, nil, "").writer(false))
	}
	return &lockedWriter{w: w}
}

// lockedWriter is w for writers in several goroutines.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// layerError is err of the layer script, with the end of its output out
// (which a verbose run showed already, a quiet one not).
func layerError(what string, err error, out string) error {
	if msg, ok := plan.HomeWriteError(out); ok {
		return errors.New(msg)
	}
	// Not the script: the command line is all of it.
	var ee *ExecError
	if errors.As(err, &ee) {
		return fmt.Errorf("%s: exited with %d%s", what, ee.Code, tailText(out, 20))
	}
	return fmt.Errorf("%s: %w%s", what, err, tailText(out, 20))
}

// tailText is the last n lines of s, indented, after a newline; "" if
// s is empty.
func tailText(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	ls := strings.Split(s, "\n")
	ls = ls[max(0, len(ls)-n):]
	return "\n  " + strings.Join(ls, "\n  ")
}

// cmpWriter is w, io.Discard if nil.
func cmpWriter(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// VMLayerDisks counts the layers in VMBasesDir and what they take.
func VMLayerDisks() (n int, used int64) {
	dir, err := VMBasesDir()
	if err != nil {
		return 0, 0
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), vmLayerPrefix) {
			n++
			used += diskUsage(filepath.Join(dir, e.Name()))
		}
	}
	return n, used
}
