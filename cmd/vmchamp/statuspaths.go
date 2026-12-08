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

// What status --verbose shows of where vmchamp keeps the project's and
// its machine's files on the host, to look into by hand: the files
// section after the machine's lines. It only looks: it makes, locks and
// changes nothing.

// pathsBudget bounds the walk of the cache dir for its size; what is not
// walked by then makes the size a lower bound ("cut short").
const pathsBudget = time.Second

// pathsMaxParts is how many of the cache dir's biggest parts the cache
// line names.
const pathsMaxParts = 5

// noneYet marks a path that is not there (yet).
var noneYet = ui.Dim("(none yet)")

// statusPaths writes the files section of p's machine m (nil: none yet),
// whose settings are s (nil: none yet) and base image reference ref ("":
// not known).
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
			// Where its files would go: those of a vm are named after it.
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
		if c.NetdApart && !isDir(mp.Run) {
			// A container's is its netd's: only on network internet or all.
			kv("runtime", "%s", ui.Dim("none · no netd"))
		} else if !isDir(mp.Run) {
			kv("runtime", "%s %s", mp.Run, ui.Dim("(none yet) · made when the machine starts"))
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
			// A container's output: no file, its engine's.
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
			// A vm's disk is on the layer, a container's image is it.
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

// pathText is path, with note dimmed after it if it is there, else
// marked as not there.
func pathText(path, note string) string {
	if _, err := os.Lstat(path); err != nil {
		return path + " " + noneYet
	}
	if note != "" {
		return path + " " + ui.Dim(note)
	}
	return path
}

// dirText is the dir path with what is in it, "" none: a machine's or a
// runtime dir holds few files.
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

// containerText is the container name, whether it is there, and the
// engine it is of: the endpoint vmchamp reaches the host's engine at and
// the engine's identity (engine.EngineID, from the container's label).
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

// logText is the log at file, with its rotated part (bridge.Old) if it
// rotates and that is there.
func logText(file string, rotates bool) string {
	parts := logParts(file, rotates)
	if _, err := os.Stat(file); err != nil {
		parts[len(parts)-1] = file + " " + noneYet
	}
	// The current one first: the one to look at.
	slices.Reverse(parts)
	return strings.Join(parts, ", ")
}

// lockText is the bridge lock at path and the bridge holding it.
func lockText(path string) string {
	h, ok, err := bridge.Holding(path)
	switch {
	case err != nil:
		return path + " " + ui.Dim("("+err.Error()+")")
	case !ok:
		return pathText(path, "· held by none")
	}
	t := "· held by bridge " + h.String()
	if h.Ready {
		t += ", ready"
	}
	return path + " " + ui.Dim(t)
}

// cacheText is vmchamp's cache dir with its size, and that of its
// biggest parts: its dirs, the vm backend's split up (vm/machines,
// vm/bases, …). It walks for pathsBudget at most.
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
	// What is left (files, the vm dir's own files) once, the parts not
	// again.
	total := check.DirUsage(ctx, root, skip...)
	for _, p := range parts {
		total = total.Add(p.use)
	}
	return root + " " + ui.Dim(cacheSizes(total, parts))
}

// cachePart is a part of the cache dir and its size.
type cachePart struct {
	name string
	use  check.DirUse
}

// cacheSizes is the cache line's note: the total, then the biggest of
// parts that take any room, at most pathsMaxParts.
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

// baseText is what m is made of: a vm's base disk dir, a container's
// image (reference and ID). Without a machine, what a new one of s would
// be made of (ref, as recorded). "" if not known.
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
		return ui.Dim("(none yet) · " + ref + " not built")
	}
	if !ok {
		return ref + " " + ui.Dim("(none yet) · not built")
	}
	return imageText(ref, b.ID)
}

// imageText is an image's reference and its ID, short.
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

// isDir tells whether path is a dir ("" is not).
func isDir(path string) bool {
	fi, err := os.Stat(path)
	return path != "" && err == nil && fi.IsDir()
}

// diskChainLines say of the vm machine in dir its root disk and the
// files below it (a features' layer, the base disk): each one's path,
// its size and what it takes on the host.
func diskChainLines(dir string) []string {
	root := filepath.Join(dir, "root.qcow2")
	if _, err := os.Stat(root); err != nil {
		root = filepath.Join(dir, "root.raw")
	}
	chain, err := engine.DiskChain(root)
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
