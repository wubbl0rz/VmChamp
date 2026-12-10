package engine

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The layer script's output reaches the spinner's detail, as a build
// step's, and out and the log whole, from stdout and stderr at once;
// the spinner's clock goes on meanwhile.
func TestLayerScriptOut(t *testing.T) {
	t.Parallel()
	var screen, out, log bytes.Buffer
	sp := ui.NewSpinner(&screen)
	sp.Set("installing the features build mise")
	w := layerScriptOut(&out, &log, sp)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			for j := range 50 {
				io.WriteString(w, strings.Repeat("x", i+1)+" line "+string(rune('a'+j%26))+"\n")
			}
		})
	}
	wg.Wait()
	io.WriteString(w, "Setting up mise (2025.1.0) ...\n")
	time.Sleep(250 * time.Millisecond) // two ticks, with no output
	sp.Stop()
	if out.Len() != log.Len() || strings.Count(out.String(), "\n") != 101 {
		t.Errorf("out %d bytes, log %d, %d lines", out.Len(), log.Len(), strings.Count(out.String(), "\n"))
	}
	if !strings.Contains(screen.String(), "installing the features build mise") || !strings.Contains(screen.String(), "Setting up mise") {
		t.Errorf("the line: %q", screen.String())
	}
}

// A layer a machine is on stays, and its base with it; one no machine
// is on stays while its base is recorded; one of a base that is neither
// goes, and that base too.
func TestPruneVMLayers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, _ := VMBasesDir()
	old := time.Now().Add(-time.Hour)
	mk := func(name, backing string) {
		p := filepath.Join(dir, name)
		os.MkdirAll(p, 0o755)
		if backing == "" {
			os.WriteFile(filepath.Join(p, vmRootFile), []byte("disk"), 0o644)
		} else if err := createQcow2(filepath.Join(p, vmOverlayFile), filepath.Join(dir, backing, vmRootFile), FormatRaw, 1<<30); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, old, old)
	}
	for _, b := range []string{"current", "oldbase", "gone"} {
		mk(b, "")
	}
	mk(VMLayerName("cache"), "current") // no machine, base recorded: the cache
	mk(VMLayerName("inuse"), "oldbase") // a machine is on it
	mk(VMLayerName("stale"), "gone")    // neither
	if err := SetBase("docker:e", "vmchamp-base:a", Base{ID: "sha256:current", Owner: "o", Disk: "current"}, false); err != nil {
		t.Fatal(err)
	}
	mdir, _ := VMMachinesDir()
	m := &vmState{Name: "vmchamp-p", Base: VMLayerName("inuse")}
	os.MkdirAll(filepath.Join(mdir, m.Name), 0o700)
	if err := m.save(filepath.Join(mdir, m.Name)); err != nil {
		t.Fatal(err)
	}
	if n, _ := PruneVMBases(io.Discard); n != 2 {
		t.Errorf("pruned %d, want the stale layer and its base", n)
	}
	var left []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		left = append(left, e.Name())
	}
	want := []string{"current", VMLayerName("cache"), VMLayerName("inuse"), "oldbase"}
	if !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
}

// A layer that a newer one of its prekey supersedes (start --recreate)
// is no cache any more: it goes once no machine is on it; the newest,
// one a machine is on and a layer of another prekey stay.
func TestPruneVMLayersSuperseded(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, _ := VMBasesDir()
	old := time.Now().Add(-time.Hour)
	mk := func(name, backing string, l *VMLayer) {
		p := filepath.Join(dir, name)
		os.MkdirAll(p, 0o755)
		if backing == "" {
			os.WriteFile(filepath.Join(p, vmRootFile), []byte("disk"), 0o644)
		} else if err := createQcow2(filepath.Join(p, vmOverlayFile), filepath.Join(dir, backing, vmRootFile), FormatRaw, 1<<30); err != nil {
			t.Fatal(err)
		}
		if l != nil {
			b, _ := json.Marshal(l)
			os.WriteFile(filepath.Join(p, vmLayerFile), b, 0o644)
		}
		os.Chtimes(p, old, old)
	}
	mk("current", "", nil)
	mk(VMLayerName("first"), "current", &VMLayer{Key: "first", Prekey: "pk", Built: "2026-12-01T10:00:00Z"})
	mk(VMLayerName("second"), "current", &VMLayer{Key: "second", Prekey: "pk", Built: "2026-12-03T10:00:00Z"})
	mk(VMLayerName("fresh"), "current", &VMLayer{Key: "fresh", Prekey: "pk", Built: "2026-12-06T10:00:00Z"})
	mk(VMLayerName("other"), "current", &VMLayer{Key: "other", Prekey: "pk2", Built: "2026-12-01T10:00:00Z"})
	if err := SetBase("docker:e", "vmchamp-base:a", Base{ID: "sha256:current", Owner: "o", Disk: "current"}, false); err != nil {
		t.Fatal(err)
	}
	mdir, _ := VMMachinesDir()
	m := &vmState{Name: "vmchamp-p", Base: VMLayerName("second")}
	os.MkdirAll(filepath.Join(mdir, m.Name), 0o700)
	if err := m.save(filepath.Join(mdir, m.Name)); err != nil {
		t.Fatal(err)
	}
	if n, _ := PruneVMBases(io.Discard); n != 1 {
		t.Errorf("pruned %d, want the first layer", n)
	}
	var left []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		left = append(left, e.Name())
	}
	want := []string{"current", VMLayerName("fresh"), VMLayerName("other"), VMLayerName("second")}
	if !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
}

// A project's custom layer is on a feature layer (or a base disk): it
// stays while its owner file is there and no newer one of that owner
// supersedes it, and keeps what it is on; a machine on it keeps the
// whole chain even when nothing else would. One whose owner is gone
// goes, the feature layer below it stays as the cache it is.
func TestPruneVMCustomLayers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, _ := VMBasesDir()
	old := time.Now().Add(-time.Hour)
	mk := func(name, backing string, l *VMLayer) {
		p := filepath.Join(dir, name)
		os.MkdirAll(p, 0o755)
		switch {
		case backing == "":
			os.WriteFile(filepath.Join(p, vmRootFile), []byte("disk"), 0o644)
		case strings.HasPrefix(backing, vmLayerPrefix):
			if err := createQcow2(filepath.Join(p, vmOverlayFile), filepath.Join(dir, backing, vmOverlayFile), FormatQcow2, 1<<30); err != nil {
				t.Fatal(err)
			}
		default:
			if err := createQcow2(filepath.Join(p, vmOverlayFile), filepath.Join(dir, backing, vmRootFile), FormatRaw, 1<<30); err != nil {
				t.Fatal(err)
			}
		}
		if l != nil {
			b, _ := json.Marshal(l)
			os.WriteFile(filepath.Join(p, vmLayerFile), b, 0o644)
		}
		os.Chtimes(p, old, old)
	}
	owners := t.TempDir()
	mine, gone := filepath.Join(owners, "a.custom.sh"), filepath.Join(owners, "b.custom.sh")
	os.WriteFile(mine, []byte("x"), 0o644)
	mk("current", "", nil)
	mk("oldbase", "", nil)
	mk(VMLayerName("feat"), "current", &VMLayer{Key: "feat", Prekey: "pk", Built: "2026-12-01T10:00:00Z"})
	mk(VMLayerName("custom1"), VMLayerName("feat"), &VMLayer{Key: "custom1", Prekey: "c1", Owner: mine, Built: "2026-12-02T10:00:00Z"})
	mk(VMLayerName("custom2"), VMLayerName("feat"), &VMLayer{Key: "custom2", Prekey: "c2", Owner: mine, Built: "2026-12-03T10:00:00Z"})
	mk(VMLayerName("orphan"), VMLayerName("feat"), &VMLayer{Key: "orphan", Prekey: "c3", Owner: gone, Built: "2026-12-03T10:00:00Z"})
	// A machine on a custom layer whose feature layer's base is no
	// recorded one any more: the chain stays.
	mk(VMLayerName("oldfeat"), "oldbase", &VMLayer{Key: "oldfeat", Prekey: "pk0", Built: "2026-11-01T10:00:00Z"})
	mk(VMLayerName("oldcustom"), VMLayerName("oldfeat"), &VMLayer{Key: "oldcustom", Prekey: "c0", Owner: gone, Built: "2026-11-01T10:00:00Z"})
	if err := SetBase("docker:e", "vmchamp-base:a", Base{ID: "sha256:current", Owner: "o", Disk: "current"}, false); err != nil {
		t.Fatal(err)
	}
	mdir, _ := VMMachinesDir()
	m := &vmState{Name: "vmchamp-p", Base: VMLayerName("oldcustom")}
	os.MkdirAll(filepath.Join(mdir, m.Name), 0o700)
	if err := m.save(filepath.Join(mdir, m.Name)); err != nil {
		t.Fatal(err)
	}
	if n, _ := PruneVMBases(io.Discard); n != 2 {
		t.Errorf("pruned %d, want the superseded custom layer and the orphan", n)
	}
	var left []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		left = append(left, e.Name())
	}
	want := []string{"current", VMLayerName("custom2"), VMLayerName("feat"), VMLayerName("oldcustom"), VMLayerName("oldfeat"), "oldbase"}
	if !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
}

// A layer's script that fails: its exit status and last lines, not the
// script (the command line is all of it).
func TestLayerErrorNoScript(t *testing.T) {
	err := layerError("running the custom setup's run_layer",
		&ExecError{Command: []string{"sh", "-c", "set -e\nsecret script"}, Code: 100}, "Reading lists\nE: Unable to locate package tree\n")
	got := err.Error()
	if strings.Contains(got, "secret script") || !strings.HasPrefix(got, "running the custom setup's run_layer: exited with 100\n") ||
		!strings.HasSuffix(got, "  E: Unable to locate package tree") {
		t.Errorf("got %q", got)
	}
}
