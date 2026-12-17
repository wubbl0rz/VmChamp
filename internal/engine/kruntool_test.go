//go:build !linux

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

func TestKrunToolFrom(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "krun")
	os.WriteFile(bin, nil, 0o755)
	env := func(v string) func(string) string {
		return func(k string) string { return map[string]string{"VMCHAMP_KRUN": v}[k] }
	}
	emb := func() (krunTool, bool) { return krunTool{path: "/c/krun", source: SourceEmbedded, version: "1"}, true }
	none := func() (krunTool, bool) { return krunTool{}, false }
	if got := krunToolFrom(env(bin), emb); got.path != bin || got.source != SourceEnv || got.version != "" || got.err != nil {
		t.Errorf("env: %+v", got)
	}
	for _, p := range []string{bin + "x", "krun"} {
		if got := krunToolFrom(env(p), emb); got.err == nil || !strings.Contains(got.err.Error(), "VMCHAMP_KRUN") {
			t.Errorf("%s: %+v", p, got)
		}
	}
	if got := krunToolFrom(env(""), emb); got.path != "/c/krun" || got.err != nil {
		t.Errorf("embedded: %+v", got)
	}
	if got := krunToolFrom(env(""), none); !errors.Is(got.err, errVMToolMissing) || !strings.Contains(got.err.Error(), "build.sh") {
		t.Errorf("none: %+v", got)
	}
}

// The helper is extracted executable, and probed.
func TestKrunBundle(t *testing.T) {
	base := filepath.Join(t.TempDir(), "vmassets")
	b := fakeBundle(t, map[string]string{
		krunBin:    "#!/bin/sh\n[ \"$1\" = probe ] || exit 1\necho '{\"Libkrun\":\"1.19.8\",\"Nested\":true,\"MaxCPUs\":8}'\n",
		"VERSIONS": "libkrun 1.19.8 commit:x\nrustc 1\n",
		gpuViewBin: "#!/bin/sh\n",
	}, nil)
	if got := krunIn(bundleDir(base, b), b); got.version != "1.19.8" {
		t.Errorf("version before it is extracted: %+v", got)
	}
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	tool := krunIn(dir, nil)
	if tool.version != "1.19.8" {
		t.Errorf("version: %+v", tool)
	}
	if fi, err := os.Stat(filepath.Join(dir, gpuViewBin)); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the viewer is not executable: %v %v", fi, err)
	}
	p, err := probeKrun(context.Background(), tool.path)
	if want := (krun.Probe{Libkrun: "1.19.8", Nested: true, MaxCPUs: 8}); err != nil || p != want {
		t.Errorf("probe: %+v, %v", p, err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	os.WriteFile(bad, []byte("#!/bin/sh\necho no hypervisor >&2\nexit 1\n"), 0o755)
	if _, err := probeKrun(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "no hypervisor") {
		t.Errorf("a failing helper: %v", err)
	}
}

// The embedded helper runs here and is the one its VERSIONS name.
func TestKrunEmbedded(t *testing.T) {
	if vmAssets == nil {
		t.Skip("built without the vmassets tag")
	}
	dir, err := extractVMAssets(filepath.Join(t.TempDir(), "vmassets"), vmAssets)
	if err != nil {
		t.Fatal(err)
	}
	tool := krunIn(dir, vmAssets)
	p, err := probeKrun(context.Background(), tool.path)
	if err != nil || p.Libkrun != tool.version || p.MaxCPUs < 1 {
		t.Errorf("%+v, %v; VERSIONS say libkrun %s", p, err, tool.version)
	}
}
