package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// pathsEnv gives the test its own XDG dirs and returns the root.
func pathsEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, env := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		dir := filepath.Join(root, strings.ToLower(env))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, dir)
	}
	// Also the user's runtime dir (containers' runtime dirs).
	t.Setenv(engine.TestUserRunEnv, filepath.Join(root, "xdg_runtime_dir"))
	return root
}

// pathsOut is p's paths block, plain, by key; a line without a key (the
// logs after the first) joins the key before.
func pathsOut(t *testing.T, p *project.Project, s *settings.Settings, m *engine.Machine, ref string) (string, map[string]string) {
	t.Helper()
	var b bytes.Buffer
	statusPaths(context.Background(), &b, p, s, m, ref)
	out := b.String() // no colours: not a terminal
	lines := map[string]string{}
	key := ""
	for _, l := range strings.Split(out, "\n") {
		if !strings.HasPrefix(l, "    ") {
			continue
		}
		if k := strings.TrimSpace(l[4:min(len(l), 15)]); k != "" {
			key = k
		}
		lines[key] += strings.TrimSpace(l[min(len(l), 15):]) + "\n"
	}
	return out, lines
}

// Missing paths say so; a vm machine not made yet has no paths of its own
// and no guest binary.
func TestStatusPathsMissing(t *testing.T) {
	pathsEnv(t)
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	out, l := pathsOut(t, p, &settings.Settings{Backend: engine.BackendVM}, nil, "vmchamp-base:abc")
	if !strings.HasPrefix(out, "\nfiles\n") {
		t.Errorf("no heading:\n%s", out)
	}
	if !strings.HasSuffix(l["runtime"], " (none yet) · made when the machine starts\n") {
		t.Errorf("runtime: %q", l["runtime"])
	}
	for _, key := range []string{"settings", "home", "machine", "lock"} {
		if !strings.Contains(l[key], "(none yet)") {
			t.Errorf("%s: %q, want (none yet)", key, l[key])
		}
	}
	if strings.Count(l["logs"], "(none yet)") != 8 {
		t.Errorf("logs: %q, want 8 not there", l["logs"])
	}
	if !strings.HasPrefix(l["guest bin"], "none") {
		t.Errorf("guest bin: %q", l["guest bin"])
	}
	if l["base"] != "(none yet) · vmchamp-base:abc not built\n" {
		t.Errorf("base: %q", l["base"])
	}
	if !strings.Contains(l["cache"], "(none yet)") {
		t.Errorf("cache: %q", l["cache"])
	}
}

// Without settings and machine: no machine lines, all eight logs.
func TestStatusPathsNoSettings(t *testing.T) {
	pathsEnv(t)
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	_, l := pathsOut(t, p, nil, nil, "")
	for _, key := range []string{"machine", "runtime", "base", "guest bin"} {
		if _, ok := l[key]; ok {
			t.Errorf("%s without a backend: %q", key, l[key])
		}
	}
	if strings.Count(l["logs"], "\n") != 8 {
		t.Errorf("logs: %q", l["logs"])
	}
}

// A running vm: its dir and runtime dir with contents, a log's rotated
// part, the guest binary it booted with, its base disk and the cache size.
func TestStatusPathsVM(t *testing.T) {
	root := pathsEnv(t)
	dir := t.TempDir()
	p := &project.Project{Name: "app", Dir: dir}
	m := &engine.Machine{Name: p.VM(), State: "running", Backend: engine.BackendVM, Image: "0123abcd"}
	vmMachine(t, m.Name, 8, "booted\n")
	console, _ := engine.ConsoleLog(m.Backend, m.Name)
	writeLog(t, bridge.Old(console), "older\n")
	bridgeLog, _ := p.BridgeLogFile()
	writeLog(t, bridgeLog, "bridge\n")
	mp := engine.PathsOf(m, "")
	if mp.Run == "" {
		t.Fatal("no runtime dir")
	}
	os.MkdirAll(mp.Run, 0o700)
	os.Chmod(filepath.Dir(mp.Run), 0o700)
	gb := filepath.Join(root, "xdg_cache_home", "vmchamp", "vm", "guestbin", "00112233")
	os.MkdirAll(gb, 0o755)
	os.WriteFile(filepath.Join(gb, "vmchamp"), []byte("elf"), 0o555)
	os.WriteFile(filepath.Join(mp.Run, "guestbin"), []byte(gb+"\n"), 0o600)
	os.WriteFile(filepath.Join(mp.Run, "qemu.pid"), []byte("1\n"), 0o600)
	bases, _ := engine.VMBasesDir()
	os.MkdirAll(filepath.Join(bases, "0123abcd"), 0o755)
	os.WriteFile(filepath.Join(bases, "0123abcd", "root.raw"), []byte("disk"), 0o644)

	_, l := pathsOut(t, p, &settings.Settings{Backend: engine.BackendVM}, m, "vmchamp-base:abc")
	mdir, _ := vmMachineDir(m.Name)
	if l["machine"] != mdir+" (console.log, console.log.1, initrd, root.qcow2, vmlinuz)\n" {
		t.Errorf("machine: %q", l["machine"])
	}
	if l["runtime"] != mp.Run+" (guestbin, qemu.pid)\n" {
		t.Errorf("runtime: %q", l["runtime"])
	}
	if w := logNameWidth(); !strings.Contains(l["logs"], fmt.Sprintf("%-*s %s\n", w, "bridge", bridgeLog)) || !strings.Contains(l["logs"], fmt.Sprintf("%-*s %s, %s\n", w, "console", console, bridge.Old(console))) {
		t.Errorf("logs: %q", l["logs"])
	}
	if l["guest bin"] != filepath.Join(gb, "vmchamp")+"\n" {
		t.Errorf("guest bin: %q", l["guest bin"])
	}
	if l["base"] != filepath.Join(bases, "0123abcd")+" (root.raw)\n" {
		t.Errorf("base: %q", l["base"])
	}
	if !regexp.MustCompile(`^\S+/vmchamp \(\d.* (KiB|MiB): vm/machines [\d.]+ MiB, `).MatchString(l["cache"]) {
		t.Errorf("cache: %q", l["cache"])
	}
}

// A container: name and engine, its netd's runtime dir if any, its image;
// no machine dir or guest binary; the console is a command (no file).
func TestStatusPathsContainer(t *testing.T) {
	pathsEnv(t)
	t.Setenv("DOCKER_HOST", "unix:///run/test-docker.sock")
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	m := &engine.Machine{Name: p.VM(), State: "running", Backend: engine.BackendContainer, Image: "vmchamp-base:abc",
		Labels: map[string]string{engineLabel: "docker:XYZ", imageLabel: "sha256:0123456789abcdef0123"}}
	_, l := pathsOut(t, p, &settings.Settings{Backend: engine.BackendContainer}, m, "vmchamp-base:abc")
	if l["machine"] != "container vmchamp-app · engine unix:///run/test-docker.sock ($DOCKER_HOST), docker:XYZ\n" {
		t.Errorf("machine: %q", l["machine"])
	}
	if l["runtime"] != "none · no netd\n" {
		t.Errorf("runtime: %q", l["runtime"])
	}
	// In network filtered (as internet and all) it has a netd.
	mf := *m
	mf.Labels = map[string]string{engineLabel: "docker:XYZ", engine.SettingLabel("network"): engine.NetFiltered}
	run := engine.PathsOf(&mf, "docker:XYZ").Run
	if _, l := pathsOut(t, p, nil, &mf, ""); l["runtime"] != run+" (none yet) · made when the machine starts\n" {
		t.Errorf("filtered runtime: %q", l["runtime"])
	}
	if _, l := pathsOut(t, p, &settings.Settings{Backend: engine.BackendContainer, Network: engine.NetFiltered}, nil, ""); l["runtime"] != "(none yet) · made when the machine starts\n" {
		t.Errorf("filtered runtime, no machine yet: %q", l["runtime"])
	}
	m.Labels[engine.SettingLabel("network")] = engine.NetClosed
	if _, l := pathsOut(t, p, nil, m, ""); l["runtime"] != "none · no netd\n" {
		t.Errorf("closed runtime: %q", l["runtime"])
	}
	if l["base"] != "vmchamp-base:abc (id 0123456789ab)\n" {
		t.Errorf("base: %q", l["base"])
	}
	if w := logNameWidth(); !strings.Contains(l["logs"], fmt.Sprintf("%-*s no file · docker logs vmchamp-app\n", w, "console")) || l["guest bin"] != "" {
		t.Errorf("a container's console or guest bin: %q %q", l["logs"], l["guest bin"])
	}

	mp := engine.PathsOf(m, "docker:XYZ")
	os.MkdirAll(mp.Run, 0o700)
	os.Chmod(filepath.Dir(mp.Run), 0o700)
	os.WriteFile(filepath.Join(mp.Run, "netd.pid"), []byte("1\n"), 0o600)
	if _, l = pathsOut(t, p, nil, m, ""); l["runtime"] != mp.Run+" (netd.pid)\n" {
		t.Errorf("runtime: %q", l["runtime"])
	}
}

// The bridge lock: missing, free (PID of a gone bridge), held (by this
// process, which has it open).
func TestLockText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.bridge.lock")
	if got := ui.Plain(lockText(path)); got != path+" (none yet)" {
		t.Errorf("no lock: %q", got)
	}
	// PID 2 (kthreadd) never has this file open.
	os.WriteFile(path, []byte("2 ready\nsince 2026-12-02T10:00:00Z\n"), 0o600)
	if got := ui.Plain(lockText(path)); got != path+" · held by none" {
		t.Errorf("free: %q", got)
	}
	release, ok, err := bridge.Lock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer release()
	got := ui.Plain(lockText(path))
	want := regexp.MustCompile(`^` + regexp.QuoteMeta(path) + ` · held by bridge pid ` + strconv.Itoa(os.Getpid()) + `, since \d{4}-\d\d-\d\dT`)
	if !want.MatchString(got) || strings.Contains(got, "ready") {
		t.Errorf("held: %q", got)
	}
	if err := bridge.SetReady(path, true); err != nil {
		t.Fatal(err)
	}
	if got := ui.Plain(lockText(path)); !strings.HasSuffix(got, ", ready") {
		t.Errorf("held, ready: %q", got)
	}
}

// The cache line: the total, then the biggest parts, at most pathsMaxParts.
func TestCacheSizes(t *testing.T) {
	root := t.TempDir()
	var parts []cachePart
	for i, n := range []int{3, 0, 1, 7, 2, 5, 4} {
		dir := filepath.Join(root, "d"+strconv.Itoa(i))
		os.Mkdir(dir, 0o755)
		if n > 0 {
			os.WriteFile(filepath.Join(dir, "f"), bytes.Repeat([]byte("x"), n<<20), 0o644)
		}
		parts = append(parts, cachePart{"d" + strconv.Itoa(i), check.DirUsage(context.Background(), dir)})
	}
	total := check.DirUsage(context.Background(), root)
	got := cacheSizes(total, parts)
	want := regexp.MustCompile(`^\(22\.\d MiB: d3 7\.0 MiB, d5 5\.0 MiB, d6 4\.0 MiB, d0 3\.0 MiB, d4 2\.0 MiB, …\)$`)
	if !want.MatchString(got) {
		t.Errorf("cacheSizes = %q", got)
	}
	if got := cacheSizes(total, nil); !regexp.MustCompile(`^\(22\.\d MiB\)$`).MatchString(got) {
		t.Errorf("without parts: %q", got)
	}
}

// An image shows its reference and short ID.
func TestImageText(t *testing.T) {
	for _, c := range []struct{ ref, id, want string }{
		{"r", "", "r"},
		{"r", "sha256:0123456789abcdef", "r (id 0123456789ab)"},
		{"r", "abc", "r (id abc)"},
	} {
		if got := ui.Plain(imageText(c.ref, c.id)); got != c.want {
			t.Errorf("imageText(%q, %q) = %q, want %q", c.ref, c.id, got, c.want)
		}
	}
}
