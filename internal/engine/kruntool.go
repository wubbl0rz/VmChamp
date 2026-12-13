//go:build !linux

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/krun"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// vmchamp-krun, the vm backend's helper on macOS (cmd/vmchamp-krun), comes
// in the same kind of bundle as QEMU on Linux (vmAssets), with the same
// cache, locks and pruning (vmassets_cache.go).

// errNoKrunTool: built without the vmassets tag and no VMCHAMP_KRUN.
var errNoKrunTool = fmt.Errorf("this vmchamp has no %s built in (VMASSETS_BUILD=1 ./build.sh builds and embeds it): %w", krunBin, errVMToolMissing)

type krunTool struct {
	path, source string
	version      string // libkrun's, from the bundle's VERSIONS; "" for VMCHAMP_KRUN
	err          error
}

// KrunTool is the vmchamp-krun to run: $VMCHAMP_KRUN for developers, else
// the embedded one, extracted once to the cache.
func KrunTool() (path string, err error) {
	t := krunToolFrom(os.Getenv, embeddedKrun)
	return t.path, t.err
}

// LookKrunTool is KrunTool without extracting anything, for vmchamp self.
func LookKrunTool() (path, source, version string, err error) {
	t := krunToolFrom(os.Getenv, lookKrun)
	return t.path, t.source, t.version, t.err
}

// krunToolFrom picks env → embedded (ok false when none is built in).
func krunToolFrom(getenv func(string) string, embedded func() (krunTool, bool)) krunTool {
	if p := getenv("VMCHAMP_KRUN"); p != "" {
		t := krunTool{path: p, source: SourceEnv}
		if !filepath.IsAbs(p) || !project.IsFile(p) {
			t.err = fmt.Errorf("VMCHAMP_KRUN=%s: not the absolute path of a file", p)
		}
		return t
	}
	if t, ok := embedded(); ok {
		return t
	}
	return krunTool{err: errNoKrunTool}
}

var embeddedKrun = sync.OnceValues(func() (krunTool, bool) {
	return krunFrom(func(base string) (string, error) {
		// The lock is held until exit, so no run removes this version under us.
		dir, _, err := useVMAssets(base, vmAssets)
		return dir, err
	})
})

func lookKrun() (krunTool, bool) {
	return krunFrom(func(base string) (string, error) { return bundleDir(base, vmAssets), nil })
}

// krunFrom is the embedded bundle's helper in the dir that dirOf gives.
func krunFrom(dirOf func(base string) (string, error)) (krunTool, bool) {
	if vmAssets == nil {
		return krunTool{}, false
	}
	base, err := vmAssetsBase()
	if err != nil {
		return krunTool{source: SourceEmbedded, err: err}, true
	}
	dir, err := dirOf(base)
	if err != nil {
		return krunTool{source: SourceEmbedded, err: err}, true
	}
	return krunIn(dir, vmAssets), true
}

// krunIn is the bundle's helper in dir, with its VERSIONS' libkrun.
func krunIn(dir string, bundle []byte) krunTool {
	t := krunTool{path: filepath.Join(dir, krunBin), source: SourceEmbedded, version: unknownVersion}
	b, err := os.ReadFile(filepath.Join(dir, "VERSIONS"))
	if err != nil {
		b, _ = bundleFile(bundle, "VERSIONS")
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "libkrun" {
			t.version = f[1]
			break
		}
	}
	return t
}

// krunProbe asks the helper what this Mac can do, once per run.
var krunProbe = sync.OnceValues(func() (krun.Probe, error) {
	bin, err := KrunTool()
	if err != nil {
		return krun.Probe{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return probeKrun(ctx, bin)
})

func probeKrun(ctx context.Context, bin string) (krun.Probe, error) {
	var p krun.Probe
	out, err := exec.CommandContext(ctx, bin, krun.CmdProbe).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return p, fmt.Errorf("%s: %w", krunBin, err)
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return p, fmt.Errorf("%s probe: %w", krunBin, err)
	}
	return p, nil
}
