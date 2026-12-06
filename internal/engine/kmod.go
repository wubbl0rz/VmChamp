package engine

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// Modules are always stored decompressed in the initramfs, so the init can
// finit_module them without MODULE_INIT_COMPRESSED_FILE. Debian's kernel
// has MODULE_DECOMPRESS=y (xz only), but other configs may not.

// ModGraph is the module dependency graph of one kernel, keyed by module
// name ("virtio_net").
type ModGraph struct {
	Path    map[string]string   // file, relative to lib/modules/<ver>
	Deps    map[string][]string // direct (or, from modules.dep, all) deps
	Builtin map[string]bool
}

func newModGraph() *ModGraph {
	return &ModGraph{Path: map[string]string{}, Deps: map[string][]string{}, Builtin: map[string]bool{}}
}

// ModName turns a module file or name into the kernel's module name:
// "kernel/net/core/failover.ko.xz" -> "failover", dashes become underscores.
func ModName(s string) string {
	s = path.Base(s)
	if i := strings.Index(s, ".ko"); i >= 0 {
		s = s[:i]
	}
	return strings.ReplaceAll(s, "-", "_")
}

// UncompressedModPath drops a .xz/.zst/.gz suffix from a module path.
func UncompressedModPath(p string) string {
	for _, ext := range []string{".xz", ".zst", ".gz"} {
		if strings.HasSuffix(p, ".ko"+ext) {
			return strings.TrimSuffix(p, ext)
		}
	}
	return p
}

// ParseModulesDep reads depmod's modules.dep ("a.ko.xz: b.ko.xz c.ko.xz").
func ParseModulesDep(r io.Reader) (*ModGraph, error) {
	g := newModGraph()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		file, deps, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("modules.dep: bad line %q", line)
		}
		n := ModName(file)
		g.Path[n] = file
		var ds []string
		for _, d := range strings.Fields(deps) {
			ds = append(ds, ModName(d))
		}
		g.Deps[n] = ds
	}
	return g, sc.Err()
}

// ParseBuiltin adds modules.builtin's names to g.Builtin.
func (g *ModGraph) ParseBuiltin(r io.Reader) error {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			g.Builtin[ModName(l)] = true
		}
	}
	return sc.Err()
}

// ParseBuiltinModinfo adds the names and aliases in modules.builtin.modinfo
// ("crc32c_generic.alias=crc32c", NUL-separated) to g.Builtin, so a
// builtin wanted by alias ("crc32c") resolves too.
func (g *ModGraph) ParseBuiltinModinfo(b []byte) {
	for _, kv := range bytes.Split(b, []byte{0}) {
		mod, rest, ok := strings.Cut(string(kv), ".")
		if !ok {
			continue
		}
		g.Builtin[ModName(mod)] = true
		if a, ok := strings.CutPrefix(rest, "alias="); ok && !strings.ContainsAny(a, ":*") {
			g.Builtin[ModName(a)] = true
		}
	}
}

// Resolve returns want and all their deps in load order (deps first),
// without builtins. An unknown module is an error.
func (g *ModGraph) Resolve(want []string) ([]string, error) {
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var order []string
	var visit func(n string, from string) error
	visit = func(n, from string) error {
		n = ModName(n)
		if g.Builtin[n] {
			return nil
		}
		switch state[n] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("module dependency cycle at %s", n)
		}
		if _, ok := g.Path[n]; !ok {
			if from != "" {
				return fmt.Errorf("module %s (needed by %s) not found", n, from)
			}
			return fmt.Errorf("module %s not found", n)
		}
		state[n] = visiting
		for _, d := range g.Deps[n] {
			if err := visit(d, n); err != nil {
				return err
			}
		}
		state[n] = done
		order = append(order, n)
		return nil
	}
	for _, w := range want {
		if err := visit(w, ""); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// DecompressModule returns a module's plain ELF, by its file name's suffix.
func DecompressModule(file string, data []byte) ([]byte, error) {
	var r io.Reader
	switch {
	case strings.HasSuffix(file, ".ko"):
		return data, nil
	case strings.HasSuffix(file, ".ko.xz"):
		x, err := xz.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		r = x
	case strings.HasSuffix(file, ".ko.zst"):
		z, err := zstd.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		defer z.Close()
		r = z
	case strings.HasSuffix(file, ".ko.gz"):
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		r = z
	default:
		return nil, fmt.Errorf("%s: not a kernel module", file)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return out, nil
}

// ModuleDepends reads "depends=" from a plain module's .modinfo section.
// Used when no modules.dep exists (Debian ships none, depmod makes it).
func ModuleDepends(ko []byte) ([]string, error) {
	f, err := elf.NewFile(bytes.NewReader(ko))
	if err != nil {
		return nil, err
	}
	s := f.Section(".modinfo")
	if s == nil {
		return nil, fmt.Errorf("no .modinfo section")
	}
	b, err := s.Data()
	if err != nil {
		return nil, err
	}
	for _, kv := range bytes.Split(b, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("depends=")); ok {
			var deps []string
			for _, d := range strings.Split(string(v), ",") {
				if d != "" {
					deps = append(deps, ModName(d))
				}
			}
			return deps, nil
		}
	}
	return nil, nil
}
