package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// leftoverBudget is how long Leftovers may walk homes for their size.
const leftoverBudget = 3 * time.Second

// Leftovers is what is left on the host of projects that are gone: their
// homes, settings, image records, logs and ssh config entries, and the
// files older vmchamps left in the cache dir (staleCache), as one item:
// what rm --leftovers deletes. A project
// with neither machine nor settings counts as gone: without them nothing
// tells its directory, and start would ask setup anew anyway.
func Leftovers(e *Env) Section {
	return Section{Title: "leftovers", Items: leftoverItems(FindLeftovers(e, false))}
}

// Leftover is one thing FindLeftovers found: Item as it would be reported
// alone, and Paths, what rm --leftovers deletes for it.
type Leftover struct {
	Item
	Kind  string // "gone project", "ssh config", "old file"; with all also "idle project", "scratch"
	Paths []string
	// Unsure, of a gone project, tells why its directory may only look
	// gone (a drive not mounted): rm asks before it deletes it.
	Unsure string
}

// RepairKinds are the kinds of Leftover that self repair removes: the
// files of older vmchamps in the cache and ssh entries of machines that
// are gone, vmchamp's own. The others (a gone project's home and
// settings) are the user's: rm --leftovers.
var RepairKinds = []string{"old file", "ssh config"}

// leftoverItems sums up ls in at most two items, as "2 gone projects (a,
// b)" with rm --leftovers as fix and "3 files of older vmchamps, 1 ssh
// config" with self repair (RepairKinds): a Warn if a project is gone or
// a file old, else a hint.
func leftoverItems(ls []Leftover) []Item {
	var items []Item
	for _, repair := range []bool{false, true} {
		var kinds, gone, old []string
		count := map[string]int{}
		status := Info
		for _, l := range ls {
			if slices.Contains(RepairKinds, l.Kind) != repair {
				continue
			}
			if count[l.Kind] == 0 {
				kinds = append(kinds, l.Kind)
			}
			count[l.Kind]++
			status = max(status, l.Status)
			switch l.Kind {
			case "gone project":
				gone = append(gone, l.Label)
			case "old file":
				old = append(old, filepath.Base(l.Paths[0]))
			}
		}
		if len(kinds) == 0 {
			continue
		}
		parts := make([]string, len(kinds))
		for i, k := range kinds {
			switch k {
			case "gone project":
				parts[i] = plural(count[k], k) + " (" + strings.Join(gone, ", ") + ")"
			case "old file":
				parts[i] = plural(count[k], "file") + " of older vmchamps (" + strings.Join(old, ", ") + ")"
			default:
				parts[i] = plural(count[k], k)
			}
		}
		it := Item{Status: status, Label: "leftovers", Detail: strings.Join(parts, ", "),
			Hint: "vmchamp rm --leftovers · removes them, after asking"}
		if repair {
			it.Hint = "vmchamp self repair · removes them, after asking"
		}
		items = append(items, it)
	}
	return items
}

// FindLeftovers finds the leftovers of e (see Leftovers); all (rm --all)
// also the projects without a machine whose directory is there ("idle
// project") and the scratch machines without one ("scratch").
func FindLeftovers(e *Env, all bool) []Leftover {
	ctx, cancel := context.WithTimeout(envCtx(e), leftoverBudget)
	defer cancel()
	in := leftoverInput{
		machines: e.Machines,
		merr:     e.MachinesErr,
		current:  e.Project,
		home:     e.Home,
		all:      all,
	}
	in.root, _ = engine.CacheRoot()
	in.cache, _ = project.ProjectsCacheDir()
	in.settings, _ = project.SettingsDir()
	in.homes, _ = project.HomesDir()
	if e.Home != "" {
		in.ssh = runcfg.SSHDir(e.Home)
	}
	return leftovers(ctx, in)
}

// leftoverInput is what leftovers looks at; the dirs may be "" or missing.
type leftoverInput struct {
	root                        string // engine.CacheRoot, for staleCache
	cache, settings, homes, ssh string // project.ProjectsCacheDir, SettingsDir, HomesDir, runcfg.SSHDir
	home                        string // the user's, for ~/ in hints
	machines                    []engine.Machine
	merr                        error
	current                     *project.Project
	all                         bool       // FindLeftovers's
	gone                        *goneCheck // nil: hostGoneCheck
}

// cacheSuffixes are the files of a project in project.ProjectsCacheDir, after its
// key, with what they are.
var cacheSuffixes = []struct{ ext, what string }{
	{".image", "image record"},
	{".build.log", "build log"},
	{".bridge.lock", "bridge lock"},
	{".bridge.log", "bridge log"},
	{".machine.lock", "machine lock"},
	{".rules", "network rules"},      // in the settings dir, next to the .conf
	{".blocked", "record of blocks"}, // there too
	{".timed", "timed rules"},        // there too
}

// staleCache are what older vmchamps made in engine.CacheRoot and no
// vmchamp makes or reads now, as filepath.Match patterns of names there,
// with what they were. The current names there: projects, vm, vmassets,
// s, queues, qbuilder-users, podman-seccomp.json (and its
// .podman-seccomp.json.tmp-* while written), engine-host-*.lock,
// engine-qbuilder.lock, bases.lock, base-*.lock, boot-host-*.lock and
// boot-host-*.filled, containers (a container's network mode).
var staleCache = []struct{ pattern, what string }{
	{"oci", "OCI layer cache"},           // the builder's base image, now a deb kernel
	{"engine.lock", "engine lock"},       // one for all engines, before engine-*.lock
	{"engine-host.lock", "engine lock"},  // one for all host engines, before engine-host-<id>.lock
	{"smolvm-state", "smolvm's state"},   // the smolvm backend's
	{"states", "saved states"},           // after .vmchamp.sh, one per machine
	{"smolvm-*", "smolvm download"},      // smolvm-<version>-<platform>
	{"builder-mounts", "smolvm builder"}, // the smolvm builder's mounts
}

// staleFiles are the leftovers of staleCache in root (engine.CacheRoot),
// each with its size, by name.
func staleFiles(ctx context.Context, root, home string) []Leftover {
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var ls []Leftover
	for _, e := range entries {
		for _, s := range staleCache {
			if ok, _ := filepath.Match(s.pattern, e.Name()); !ok {
				continue
			}
			path := filepath.Join(root, e.Name())
			detail := s.what + " of an older vmchamp"
			if e.IsDir() {
				detail += ", " + diskUsage(ctx, path).String()
			}
			ls = append(ls, Leftover{Item: Item{
				Status: Warn, Label: tilde(home, path), Detail: detail,
				Hint: "rm -rf " + hintPath(home, path),
			}, Kind: "old file", Paths: []string{path}})
			break
		}
	}
	return ls
}

// projectKeyRe is a project key (project.Project.Key): name, dash, 8 hex digits.
var projectKeyRe = regexp.MustCompile(`^([a-z_][a-z0-9_-]*)-[0-9a-f]{8}$`)

// leftoverFiles are the files of one project key on the host.
type leftoverFiles struct {
	key, name string
	home      string   // kept home, "" if none
	settings  string   // settings file, "" if none
	files     []string // in the cache dir, and the network rules (.rules)
}

// leftovers finds the files of projects without a machine whose directory
// is gone or unknown (no settings), ssh config entries without a machine
// or project.
func leftovers(ctx context.Context, in leftoverInput) []Leftover {
	// Without the machines only what is gone for sure is reported.
	known := in.merr == nil
	inUse := map[string]bool{} // keys with a machine, or the current project
	named := map[string]bool{} // names with a machine, or the current project
	for _, m := range in.machines {
		name := project.NameOf(m.Name)
		named[name] = true
		if dir := m.Labels[engine.ProjectLabel]; dir != "" || m.Labels[engine.ScratchLabel] == "true" {
			inUse[(&project.Project{Name: name, Dir: dir}).Key()] = true
		}
	}
	if in.current != nil {
		inUse[in.current.Key()] = true
		named[in.current.Name] = true
	}

	if in.gone == nil {
		in.gone = hostGoneCheck()
	}
	var items []Leftover
	keys := collectLeftovers(in)
	gone := map[string][]int{} // name -> indexes in items of gone projects
	for _, k := range keys {
		if inUse[k.key] {
			continue
		}
		dir := settingsDir(k.settings, k)
		kind := "gone project"
		unsure := ""
		switch {
		case dir != "":
			if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
				// Still there (or cannot tell): only without a machine, not gone.
				if !in.all {
					named[k.name] = true
					continue
				}
				kind = "idle project"
				break
			}
			unsure = in.gone.why(dir)
		case !known:
			continue
		case k.settings != "":
			// Settings that name no directory: a scratch machine without one.
			if !in.all || (&project.Project{Name: k.name}).Key() != k.key {
				named[k.name] = true
				continue
			}
			kind = "scratch"
		default:
			// No settings: rm kept the home (it asked), which is no
			// leftover; the rest of the project is.
			k.home = ""
			if len(k.files) == 0 {
				continue
			}
		}
		it, paths := leftoverItem(ctx, k, kind, dir, unsure, in.home)
		gone[k.name] = append(gone[k.name], len(items))
		items = append(items, Leftover{Item: it, Kind: kind, Paths: paths, Unsure: unsure})
	}

	if known && in.ssh != "" {
		confs, _ := filepath.Glob(filepath.Join(in.ssh, "*.conf"))
		for _, c := range confs {
			name := strings.TrimSuffix(filepath.Base(c), ".conf")
			if named[name] {
				continue
			}
			if idx := gone[name]; len(idx) == 1 {
				// The entry of that gone project: one rm for both.
				it := &items[idx[0]]
				it.Detail += ", ssh config"
				it.Hint += " " + hintPath(in.home, c)
				it.Paths = append(it.Paths, c)
				continue
			}
			items = append(items, Leftover{Item: Item{
				Status: Info, Label: "ssh config " + name,
				Detail: "no machine and no project named " + name,
				Hint:   "rm " + hintPath(in.home, c),
			}, Kind: "ssh config", Paths: []string{c}})
		}
	}
	return append(items, staleFiles(ctx, in.root, in.home)...)
}

// leftoverItem is the item for the files k of a project without a machine,
// and their paths; kind is its Leftover.Kind, dir its directory, "" if
// unknown, unsure why it may only look gone (Leftover.Unsure).
func leftoverItem(ctx context.Context, k leftoverFiles, kind, dir, unsure, home string) (Item, []string) {
	var whats, paths []string
	if k.home != "" {
		whats = append(whats, "home "+diskUsage(ctx, k.home).String())
		paths = append(paths, k.home)
	}
	if k.settings != "" {
		whats = append(whats, "settings")
		paths = append(paths, k.settings)
	}
	for _, f := range k.files {
		for _, s := range cacheSuffixes {
			if strings.HasSuffix(f, s.ext) {
				whats = append(whats, s.what)
				break
			}
		}
	}
	paths = append(paths, k.files...)
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = hintPath(home, p)
	}
	hint := "rm -rf " + strings.Join(quoted, " ")
	if k.home != "" {
		// Homes hold read-only dirs (Go's module cache) rm cannot empty.
		hint = "chmod -R u+w " + hintPath(home, k.home) + " && " + hint
	}
	it := Item{Status: Warn, Label: k.name, Hint: hint}
	list := strings.Join(whats, ", ")
	switch {
	case kind == "idle project":
		it.Status, it.Detail = Info, fmt.Sprintf("no machine (%s): %s", dir, list)
	case kind == "scratch":
		it.Status, it.Detail = Info, "scratch, no machine: "+list
	case dir != "" && unsure != "":
		it.Detail = fmt.Sprintf("project not found (%s; %s): %s", dir, unsure, list)
	case dir != "":
		it.Detail = fmt.Sprintf("project gone (%s): %s", dir, list)
	default:
		it.Detail = "no machine, no settings: " + list
	}
	return it, paths
}

// collectLeftovers gathers the files of every project key in the dirs of in,
// sorted by key.
func collectLeftovers(in leftoverInput) []leftoverFiles {
	byKey := map[string]*leftoverFiles{}
	get := func(key string) *leftoverFiles {
		m := projectKeyRe.FindStringSubmatch(key)
		if m == nil {
			return nil
		}
		if byKey[key] == nil {
			byKey[key] = &leftoverFiles{key: key, name: m[1]}
		}
		return byKey[key]
	}
	for _, d := range subdirs(in.homes) {
		if k := get(filepath.Base(d)); k != nil {
			k.home = d
		}
	}
	if entries, err := os.ReadDir(in.settings); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if key, ok := strings.CutSuffix(e.Name(), ".conf"); ok {
				if k := get(key); k != nil {
					k.settings = filepath.Join(in.settings, e.Name())
				}
			} else if key, ok := cutAny(e.Name(), ".rules", ".blocked", ".timed"); ok {
				if k := get(key); k != nil {
					k.files = append(k.files, filepath.Join(in.settings, e.Name()))
				}
			}
		}
	}
	if entries, err := os.ReadDir(in.cache); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			for _, s := range cacheSuffixes {
				key, ok := strings.CutSuffix(e.Name(), s.ext)
				if k := get(key); ok && k != nil {
					k.files = append(k.files, filepath.Join(in.cache, e.Name()))
					break
				}
			}
		}
	}
	var keys []leftoverFiles
	for _, k := range byKey {
		keys = append(keys, *k)
	}
	slices.SortFunc(keys, func(a, b leftoverFiles) int { return strings.Compare(a.key, b.key) })
	return keys
}

// settingsDir is the project directory a settings file names in its
// first line (settings.Format), "" if it names none or one whose key is
// not k's.
func settingsDir(path string, k leftoverFiles) string {
	if path == "" {
		return ""
	}
	b, _ := readHead(path, 4096)
	line, _, _ := strings.Cut(string(b), "\n")
	dir, ok := strings.CutPrefix(line, "# vmchamp setup for ")
	if !ok {
		return ""
	}
	dir, _, ok = strings.Cut(dir, "; change it with")
	if !ok || !filepath.IsAbs(dir) {
		return ""
	}
	if (&project.Project{Name: k.name, Dir: dir}).Key() != k.key {
		return ""
	}
	return dir
}

// hintPath is path for a command in a Hint: ~/… under home where the shell
// expands that, else quoted.
func hintPath(home, path string) string {
	if t := tilde(home, path); strings.HasPrefix(t, "~/") && shq.Word(t[2:]) == t[2:] {
		return t
	}
	return shq.Word(path)
}

// cutAny is s without the first of suffixes it ends in.
func cutAny(s string, suffixes ...string) (string, bool) {
	for _, x := range suffixes {
		if k, ok := strings.CutSuffix(s, x); ok {
			return k, true
		}
	}
	return s, false
}
