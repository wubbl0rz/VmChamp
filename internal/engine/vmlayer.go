package engine

// Feature layers of the vm backend: VMBasesDir/layer-<key> holds a read-only
// qcow2 overlay on the base disk plus layer.json; machines get overlays on it.
// PruneVMBases keeps a layer while a machine uses it, or while it is the
// newest of its prekey on the recorded base (the cache for the next project).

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

const vmLayerPrefix = "layer-"

const vmLayerFile = "layer.json"

// VMLayer is a layer's record (layer.json).
type VMLayer struct {
	Key    string `json:"key"`
	Prekey string `json:"prekey"`
	// Base is the base disk dir (Base.Disk) its root.qcow2 is on.
	Base     string            `json:"base"`
	Features []string          `json:"features"`
	Sources  map[string]string `json:"sources,omitempty"`
	// Target (plan.TargetText) lets the host probe the sources again.
	Target string `json:"target"`
	Built  string `json:"built"` // RFC 3339
	// Owner is VMLayerOptions' Owner: a custom layer's file.
	Owner string `json:"owner,omitempty"`
}

// VMLayerName is the dir name of the layer key.
func VMLayerName(key string) string { return vmLayerPrefix + key }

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

// VMLayersOf are the complete layers of prekey, newest first.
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

// VMLayerFiles is a layer's files (for CopyVMDisk) and record.
type VMLayerFiles struct {
	Files VMBaseFiles
	Layer VMLayer
}

// VMLayerOptions are BuildVMLayer's inputs.
type VMLayerOptions struct {
	Base     VMBaseFiles // the base disk
	BaseName string      // its dir's name (Base.Disk)
	Prekey   string      // plan.LayerPrekey
	Features []string
	User     string // the machine's user (the base's)
	Script   string // plan.LayerScript, run as root
	CPUs     int
	MemMiB   int
	// Arch is the base's GOARCH if it is emulated (UpOptions.Arch).
	Arch string
	// Log gets the script's output as it comes.
	Log io.Writer
	// Spinner (nil when verbose) shows the stage and the script's last output line.
	Spinner *ui.Spinner
	// Fresh (start --recreate) makes a new layer beside one of the same
	// sources (plan.FreshLayerKey), since machines may still use that one.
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

// BuildVMLayer boots a throwaway VM (network internet, no project mounts) on
// an overlay of o.Base, runs o.Script as root and plan.LayerCleanup, and
// keeps the layer only after a clean power-off. The dir is named by
// plan.LayerKey of the installed sources; one made meanwhile wins.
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
	// Keeps PruneVMBases away while it is made.
	release, ok := holdDir(tmp)
	if !ok {
		return VMLayerFiles{}, fmt.Errorf("layer: cannot lock %s", tmp)
	}
	defer release()
	bsize, err := diskSize(o.Base.Root, o.Base.Format)
	if err != nil {
		return VMLayerFiles{}, err
	}
	detail := func(d string) {
		if o.Spinner != nil {
			o.Spinner.Detail(d)
		}
	}
	detail("copying the base disk")
	// The base's size, so vmchamp-growfs finds nothing to grow in the layer.
	if err := CopyVMDisk(o.Base, tmp, int((bsize+1<<30-1)>>30)); err != nil {
		return VMLayerFiles{}, err
	}
	name := ".layer-" + o.Prekey
	s := &vmState{
		Name: name, User: o.User, Base: o.BaseName, CPUs: max(o.CPUs, 2), MemMiB: max(o.MemMiB, 2048),
		DiskGiB: int(bsize >> 30), Network: NetInternet, Labels: map[string]string{},
		// dpkg/rpm fsyncs are costly and pointless: the layer is kept only
		// after a clean power-off, then synced (syncPath).
		noFlush: true,
	}
	if Emulated(o.Arch) {
		s.Arch = o.Arch
	}
	run, err := vmRuntimeDir(name)
	if err != nil {
		return VMLayerFiles{}, err
	}
	// A throwaway host key, removed below.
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
	// Its package downloads are gone again; every machine keeps the layer.
	if err := trimDisk(filepath.Join(tmp, vmOverlayFile)); err != nil {
		ui.Sub(cmpWriter(o.Log), "giving back the layer's free space: %v", err)
	}
	// noFlush: QEMU wrote it on exit without a flush.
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
	// Read-only from now on: machines' overlays sit on it.
	if err := os.Chmod(filepath.Join(tmp, vmOverlayFile), 0o444); err != nil {
		return VMLayerFiles{}, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return VMLayerFiles{}, err
	}
	final := filepath.Join(dir, VMLayerName(l.Key))
	if f := vmBaseFiles(final); f.complete() {
		// Another build made the same key meanwhile: use that one.
		if have, err := readVMLayer(final); err == nil {
			return VMLayerFiles{Files: f, Layer: *have}, nil
		}
	}
	os.RemoveAll(final) // incomplete
	if err := os.Rename(tmp, final); err != nil {
		return VMLayerFiles{}, err
	}
	// The overlay's backing file is the base, not tmp, so the rename is safe.
	return VMLayerFiles{Files: vmBaseFiles(final), Layer: l}, nil
}

// vmPoweroff powers the VM off from inside and waits for it to end; if it
// does not in time, it is stopped and that is an error (no clean layer).
func vmPoweroff(ctx context.Context, run string, t *SSHTarget) error {
	pid, ok := vmAlive(run)
	if !ok {
		return errors.New("the layer's VM ended before its power-off")
	}
	p, ok := openVM(pid, run)
	if !ok {
		return errors.New("the layer's VM ended before its power-off")
	}
	defer p.close()
	// The session dies with the VM, so its error means nothing.
	_ = SSHRun(ctx, t, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"systemctl", "poweroff", "--no-block"}, Stdout: io.Discard, Stderr: io.Discard}})
	if p.wait(vmLayerShutdown) {
		vmCleanup(run)
		return nil
	}
	vmStop(context.Background(), run, 5*time.Second)
	return fmt.Errorf("the layer's VM did not power off within %s", vmLayerShutdown)
}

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

// layerScriptOut is the layer script's stdout+stderr writer: out, log and
// sp's detail. Locked, as the session copies each stream in its own goroutine.
func layerScriptOut(out *bytes.Buffer, log io.Writer, sp *ui.Spinner) io.Writer {
	w := io.MultiWriter(out, cmpWriter(log))
	if sp != nil {
		w = io.MultiWriter(w, newProgress(sp, false, nil, "").writer(false))
	}
	return &lockedWriter{w: w}
}

// lockedWriter serializes writes from several goroutines.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// layerError is the layer script's err (what it did) with the tail of
// its output.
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

// tailText is the last n lines of s, indented after a newline; "" if s is empty.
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
