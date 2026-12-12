package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The files section of status --verbose: where the project's and machine's
// files are on the host. Read-only: it creates and locks nothing.

// pathsBudget bounds the cache dir size walk; past it the size is a lower bound.
const pathsBudget = time.Second

// pathsMaxParts is how many of the biggest cache parts the cache line names.
const pathsMaxParts = 5

var noneYet = ui.Dim("(none yet)")

// statusPaths writes the files section; m and s may be nil, ref "".
func statusPaths(ctx context.Context, w io.Writer, p *project.Project, s *settings.Settings, m *engine.Machine, ref string) {
	ui.Section(w, "files")
	kv := func(key, f string, a ...any) { ui.KV(w, key, f, a...) }
	kv("dir", "%s", p.Dir)
	if f, err := project.ConfigFile(); err == nil {
		kv("config", "%s", pathText(f, "· user "+p.User))
	}
	if f, err := p.SettingsFile(); err == nil {
		kv("settings", "%s", pathText(f, ""))
	}
	if dir, err := p.HomeDir(); err == nil {
		kv("home", "%s", pathText(dir, ""))
	}

	backend := ""
	switch {
	case m != nil:
		backend = m.Backend
	case s != nil:
		backend = s.Backend
	}
	var mp engine.MachinePaths
	if backend != "" {
		mm := m
		if mm == nil {
			// Where its files would go: a vm's are named after it.
			mm = &engine.Machine{Name: p.VM(), Backend: backend}
		}
		eng := ""
		if m != nil {
			eng = m.Labels[engineLabel]
		}
		mp = engine.PathsOf(mm, eng)
		c := engine.CapsOf(backend)
		if c.HostEngine {
			kv("machine", "%s", containerText(mm.Name, m != nil, eng))
		} else {
			kv("machine", "%s", dirText(mp.Dir))
		}
		if c.NetdApart && !isDir(mp.Run) && !onNetd(m, s, backend) {
			// A container's runtime dir is its netd's: none in network closed.
			kv("runtime", "%s", ui.Dim("none · no netd"))
		} else if !isDir(mp.Run) {
			// A container not made yet has no path: its engine names it.
			kv("runtime", "%s", strings.TrimPrefix(mp.Run+" "+ui.Dim("(none yet) · made when the machine starts"), " "))
		} else {
			kv("runtime", "%s", dirText(mp.Run))
		}
	}

	for i, src := range sourcesOf(backend, logSources) {
		key := ""
		if i == 0 {
			key = "logs"
		}
		if src.output {
			// A container's output: kept by its engine, no file.
			kv(key, "%-*s %s", logNameWidth(), src.name, ui.Dim("no file · ")+outputCommand(p, m))
			continue
		}
		file, err := src.file(p)
		if err != nil {
			continue
		}
		kv(key, "%-*s %s", logNameWidth(), src.name, logText(file, src.rotates))
	}
	if lock, err := p.BridgeLockFile(); err == nil {
		kv("lock", "%s", lockText(lock))
	}
	if cache, err := project.CacheDir(); err == nil {
		kv("cache", "%s", cacheText(ctx, cache))
	}
	if b := baseText(m, s, ref, mp); b != "" {
		key := "base"
		if m != nil && m.Labels[plan.LayerLabel] != "" {
			// A vm's disk sits on the layer; a container's image is the layer.
			key = "layer"
			if m.Caps().Artifact == engine.ArtifactImage {
				b = plan.LayerImage(m.Labels[plan.LayerLabel]) + " " + ui.Dim("on "+b)
			}
		}
		kv(key, "%s", b)
	}
	if m != nil && m.Caps().HostDisk && mp.Dir != "" {
		for i, l := range diskChainLines(mp.Dir) {
			key := ""
			if i == 0 {
				key = "disk"
			}
			kv(key, "%s", l)
		}
	}
	if engine.CapsOf(backend).HostGuestBin {
		bin := ui.Dim("none · the machine does not run")
		if mp.GuestBin != "" {
			bin = pathText(filepath.Join(mp.GuestBin, plan.GuestBinName), "")
		}
		kv("guest bin", "%s", bin)
	}
}

// emptyPaths is the files section of a project with neither settings
// nor a machine: only what exists (the config, the builder's logs, the
// cache), then that the rest comes with the first start.
func emptyPaths(ctx context.Context, w io.Writer, p *project.Project) {
	ui.Section(w, "files")
	kv := func(key, f string, a ...any) { ui.KV(w, key, f, a...) }
	there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	kv("dir", "%s", p.Dir)
	if f, err := project.ConfigFile(); err == nil && there(f) {
		kv("config", "%s", pathText(f, "· user "+p.User))
	}
	if dir, err := p.HomeDir(); err == nil && there(dir) {
		kv("home", "%s", pathText(dir, ""))
	}
	key := "logs"
	for _, src := range sourcesOf("", logSources) {
		if src.output {
			continue
		}
		if file, err := src.file(p); err == nil && there(file) {
			kv(key, "%-*s %s", logNameWidth(), src.name, logText(file, src.rotates))
			key = ""
		}
	}
	if lock, err := p.BridgeLockFile(); err == nil && there(lock) {
		kv("lock", "%s", lockText(lock))
	}
	if cache, err := project.CacheDir(); err == nil && there(cache) {
		kv("cache", "%s", cacheText(ctx, cache))
	}
	fmt.Fprintln(w, "    "+ui.Dim("the project's files are made at its first start"))
}

// pathText is path with note if it exists, else marked as missing.
func pathText(path, note string) string {
	if _, err := os.Lstat(path); err != nil {
		return path + " " + noneYet
	}
	if note != "" {
		return path + " " + ui.Dim(note)
	}
	return path
}

// dirText is dir with its entries listed (machine and runtime dirs hold few).
func dirText(dir string) string {
	if dir == "" {
		return ui.Dim("none")
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return dir + " " + noneYet
	case err != nil:
		return dir + " " + ui.Dim("("+err.Error()+")")
	case len(entries) == 0:
		return dir + " " + ui.Dim("(empty)")
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return dir + " " + ui.Dim("("+strings.Join(names, ", ")+")")
}

// containerText is the container name, whether it exists, and its engine
// (endpoint and engine.EngineID from the label).
func containerText(name string, there bool, eng string) string {
	t := "container " + name
	if !there {
		t += " " + noneYet
	}
	var on []string
	if ep, err := engine.HostEndpoint(); err == nil {
		on = append(on, ep.Host+" ("+ep.Source+")")
	}
	if eng != "" {
		on = append(on, eng)
	}
	if len(on) > 0 {
		t += " " + ui.Dim("· engine "+strings.Join(on, ", "))
	}
	return t
}

// logText is the log at file plus its rotated part (bridge.Old) if present.
func logText(file string, rotates bool) string {
	parts := logParts(file, rotates)
	if _, err := os.Stat(file); err != nil {
		parts[len(parts)-1] = file + " " + noneYet
	}
	// The current one first.
	slices.Reverse(parts)
	return strings.Join(parts, ", ")
}

func lockText(path string) string {
	h, ok, err := bridge.Holding(path)
	switch {
	case err != nil:
		return path + " " + ui.Dim("("+err.Error()+")")
	case !ok:
		return pathText(path, "· not held")
	}
	t := "· held by bridge " + h.String()
	if h.Ready {
		t += ", ready"
	}
	return path + " " + ui.Dim(t)
}

// cacheText is the cache dir with its size and its biggest parts (the vm
// dir split up), walking for pathsBudget at most.
func cacheText(ctx context.Context, root string) string {
	if _, err := os.Lstat(root); err != nil {
		return root + " " + noneYet
	}
	ctx, cancel := context.WithTimeout(ctx, pathsBudget)
	defer cancel()
	var parts []cachePart
	var skip []string
	add := func(dir, name string) {
		parts = append(parts, cachePart{name, check.DirUsage(ctx, dir)})
		skip = append(skip, dir)
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if e.Name() != "vm" {
			add(dir, e.Name())
			continue
		}
		sub, _ := os.ReadDir(dir)
		for _, s := range sub {
			if s.IsDir() {
				add(filepath.Join(dir, s.Name()), "vm/"+s.Name())
			}
		}
	}
	// The rest (loose files), skipping the parts already counted.
	total := check.DirUsage(ctx, root, skip...)
	for _, p := range parts {
		total = total.Add(p.use)
	}
	return root + " " + ui.Dim(cacheSizes(total, parts))
}

type cachePart struct {
	name string
	use  check.DirUse
}

// cacheSizes is the total, then up to pathsMaxParts non-empty biggest parts.
func cacheSizes(total check.DirUse, parts []cachePart) string {
	ps := slices.DeleteFunc(slices.Clone(parts), func(p cachePart) bool { return p.use.Bytes() == 0 })
	slices.SortStableFunc(ps, func(a, b cachePart) int {
		return cmp.Or(cmp.Compare(b.use.Bytes(), a.use.Bytes()), strings.Compare(a.name, b.name))
	})
	t := "(" + total.String()
	if len(ps) > 0 {
		var s []string
		for _, p := range ps[:min(len(ps), pathsMaxParts)] {
			s = append(s, p.name+" "+p.use.String())
		}
		if len(ps) > pathsMaxParts {
			s = append(s, "…")
		}
		t += ": " + strings.Join(s, ", ")
	}
	return t + ")"
}

// baseText is what m is made of (a vm's base disk dir, a container's
// image); without m, what a new one of s would use. "" if unknown.
func baseText(m *engine.Machine, s *settings.Settings, ref string, mp engine.MachinePaths) string {
	switch {
	case m != nil && m.Caps().Artifact == engine.ArtifactDisk:
		if mp.Base == "" {
			return ""
		}
		return dirText(mp.Base)
	case m != nil:
		return imageText(m.Image, m.Labels[imageLabel])
	case s == nil || ref == "":
		return ""
	}
	_, b, ok := engine.NewestBase(ref)
	if engine.CapsOf(s.Backend).Artifact == engine.ArtifactDisk {
		if f, has := engine.VMBaseOf(b); ok && has {
			return dirText(f.Dir)
		}
		return ref + " " + ui.Dim("(none yet) · not built")
	}
	if !ok {
		return ref + " " + ui.Dim("(none yet) · not built")
	}
	return imageText(ref, b.ID)
}

func imageText(ref, id string) string {
	if id == "" {
		return ref
	}
	_, hex, found := strings.Cut(id, ":")
	if !found {
		hex = id
	}
	return ref + " " + ui.Dim("(id "+hex[:min(len(hex), 12)]+")")
}

// onNetd tells whether container machine m (nil: by its settings s) has
// a netd: in every network mode but closed.
func onNetd(m *engine.Machine, s *settings.Settings, backend string) bool {
	if m != nil {
		return engine.OnNetd(m)
	}
	return s != nil && !engine.IsolatedNetwork(cmp.Or(s.Network, engine.DefaultNetwork(backend)))
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return path != "" && err == nil && fi.IsDir()
}

// diskChainLines list the vm's disk chain in dir (root disk, features
// layer, base) with size and host usage.
func diskChainLines(dir string) []string {
	chain, err := engine.DiskChain(filepath.Join(dir, "root.qcow2"))
	var ls []string
	for i, l := range chain {
		arrow := ""
		if i > 0 {
			arrow = "↳ "
		}
		ls = append(ls, arrow+l.Path+" "+ui.Dim(fmt.Sprintf("(%s, %s of %s on the host)", l.Format, ui.Bytes(l.Allocated), ui.Bytes(l.Size))))
	}
	if err != nil {
		ls = append(ls, ui.Dim(err.Error()))
	}
	return ls
}
