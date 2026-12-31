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
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// leftoverBudget is how long Leftovers may walk homes for their size.
const leftoverBudget = 3 * time.Second

// Leftovers is what gone projects left on the host: what rm --leftovers
// deletes. A project with neither machine nor settings counts as gone:
// nothing tells its directory, and start would ask setup anew anyway.
func Leftovers(e *Env) Section {
	ls := FindLeftovers(e, false)
	if e != nil {
		ls = append(ls, staleSetupLeftovers(e.Home)...)
	}
	items := leftoverItems(ls)
	if e != nil && len(e.Kept) > 0 {
		items = append(items, Item{Status: Info, Show: true, Label: "leftovers", Detail: KeptText(e.Kept)})
	}
	return Section{Title: "leftovers", Items: items}
}

// KeptLeftover is a project that looks gone, but an engine that does not
// answer may hold its machine.
type KeptLeftover struct{ Name, Engine string }

// KeptText is "kept app, web: the engine X does not answer and may have
// their machines".
func KeptText(ks []KeptLeftover) string {
	var names, engines []string
	for _, k := range ks {
		names = append(names, k.Name)
		if !slices.Contains(engines, k.Engine) {
			engines = append(engines, k.Engine)
		}
	}
	what, do := "the engine ", " does"
	if len(engines) > 1 {
		what, do = "the engines ", " do"
	}
	its := "its machine"
	if len(names) > 1 {
		its = "their machines"
	}
	return "kept " + strings.Join(names, ", ") + ": " + what + strings.Join(engines, ", ") + do + " not answer and may have " + its
}

// Leftover is one thing FindLeftovers found: Item as it would be reported
// alone, and Paths, what rm --leftovers deletes for it.
type Leftover struct {
	Item
	Kind  string // "gone project", "ssh entry"; with all also "idle project", "scratch"
	Paths []string
	// Unsure, of a gone project, tells why its directory may only look
	// gone (a drive not mounted): rm asks before it deletes it.
	Unsure string
	// Home: Paths has its home, the user's data: rm asks too.
	Home bool
	// Key is the project's, "" if it is none; Dir its directory, "" unknown.
	Key, Dir string
}

// RepairKinds are the kinds of Leftover that self repair removes, vmchamp's
// own: ssh entries of machines that are gone, and what another setup that is
// gone left in ~/.ssh ("ssh setup": Leftovers only, never FindLeftovers, so
// rm --leftovers leaves it to self repair). The others are the user's: rm
// --leftovers.
var RepairKinds = []string{"ssh entry", "ssh setup"}

// leftoverItems sums up ls in at most two items: "2 gone projects (a, b)"
// with rm --leftovers (or move --relink when a gone project's settings name
// its directory), and "1 ssh entry" with self repair (RepairKinds).
func leftoverItems(ls []Leftover) []Item {
	var items []Item
	for _, repair := range []bool{false, true} {
		var kinds, gone []string
		relink := false
		count := map[string]int{}
		status, show := Info, false
		for _, l := range ls {
			if slices.Contains(RepairKinds, l.Kind) != repair {
				continue
			}
			if count[l.Kind] == 0 {
				kinds = append(kinds, l.Kind)
			}
			count[l.Kind]++
			status, show = max(status, l.Status), show || l.Show
			if l.Kind == "gone project" {
				gone = append(gone, l.Label)
				relink = relink || slices.ContainsFunc(l.Paths, func(p string) bool { return strings.HasSuffix(p, project.SettingsExt) })
			}
		}
		if len(kinds) == 0 {
			continue
		}
		parts := make([]string, len(kinds))
		for i, k := range kinds {
			if k == "gone project" {
				parts[i] = plural(count[k], k) + " (" + strings.Join(gone, ", ") + ")"
			} else {
				parts[i] = plural(count[k], k)
			}
		}
		it := Item{Status: status, Show: show, Label: "leftovers", Detail: strings.Join(parts, ", "),
			Hint: "vmchamp rm --leftovers · removes them"}
		if relink {
			it.Hint = "vmchamp move --relink · takes one over in the current directory; vmchamp rm --leftovers removes them"
		}
		if repair {
			it.Hint = "vmchamp self repair · removes them"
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
		silent:   e.Silent,
	}
	in.cache, _ = project.ProjectsCacheDir()
	in.settings, _ = project.SettingsDir()
	in.homes, _ = project.HomesDir()
	in.forks, _ = project.ForkDir()
	if e.Home != "" {
		// This setup's entries only: another setup's (VMCHAMP_DIR,
		// XDG_CONFIG_HOME) are in a subdir of their own, never leftovers.
		cfg, _ := project.ConfigDir()
		in.ssh = runcfg.SetupOf(e.Home, cfg).Dir
	}
	in.kept = &e.Kept
	e.Kept = nil
	return leftovers(ctx, in)
}

// leftoverInput is what leftovers looks at; the dirs may be "" or missing.
type leftoverInput struct {
	cache, settings, homes, ssh string // project.ProjectsCacheDir, SettingsDir, HomesDir, runcfg.Setup.Dir
	forks                       string // project.ForkDir: the journals of fork's receives
	home                        string // the user's, for ~/ in hints
	machines                    []engine.Machine
	merr                        error
	current                     *project.Project
	all                         bool       // FindLeftovers's
	gone                        *goneCheck // nil: hostGoneCheck
	silent                      func(settings string) string
	kept                        *[]KeptLeftover
}

// cacheSuffixes are the files of a project in project.ProjectsCacheDir, after its
// key, with what they are.
var cacheSuffixes = []struct{ ext, what string }{
	{".build.log", "build log"},
	{".bridge.lock", "bridge lock"},
	{".bridge.log", "bridge log"},
	{".machine.lock", "machine lock"},
	{".rules", "network rules"},      // in the settings dir, next to the settings
	{".blocked", "record of blocks"}, // there too
	{".sshfs.json", "record of sshfs mounts"},
}

// projectKeyRe is a project key (project.Project.Key): name, dash, 8 hex digits.
var projectKeyRe = regexp.MustCompile(`^([a-z_][a-z0-9_-]*)-[0-9a-f]{8}$`)

// leftoverFiles are the files of one project key on the host.
type leftoverFiles struct {
	key, name string
	home      string   // kept home, "" if none
	settings  string   // settings file, "" if none
	files     []string // in the cache dir, and the network rule files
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
		if in.silent != nil {
			if eng := in.silent(k.settings); eng != "" {
				named[k.name] = true
				*in.kept = append(*in.kept, KeptLeftover{k.name, eng})
				continue
			}
		}
		it, paths := leftoverItem(ctx, k, kind, dir, unsure, in.home)
		gone[k.name] = append(gone[k.name], len(items))
		items = append(items, Leftover{Item: it, Kind: kind, Paths: paths, Unsure: unsure, Home: k.home != "", Key: k.key, Dir: dir})
	}

	// What a fork's receive that broke off left (killed: it removes its
	// own otherwise); the next receive removes it too.
	if in.forks != "" {
		for _, sf := range fork.Stale(in.forks) {
			var quoted []string
			for _, d := range sf.Dirs {
				quoted = append(quoted, hintPath(in.home, d))
			}
			detail := "left by a vmchamp fork to this host that broke off"
			if len(quoted) > 0 {
				detail += ": " + strings.Join(quoted, ", ")
			}
			items = append(items, Leftover{Item: Item{
				Status: Info, Label: "fork temp dirs", Detail: detail,
				Hint: "rm -rf " + strings.Join(append(quoted, hintPath(in.home, sf.Journal)), " "),
			}, Kind: "broken-off fork", Paths: append(slices.Clone(sf.Dirs), sf.Journal)})
		}
	}

	// An entry names no backend: any engine may have its machine.
	if known && in.ssh != "" && (in.silent == nil || in.silent("") == "") {
		confs, _ := filepath.Glob(filepath.Join(in.ssh, "*.conf"))
		for _, c := range confs {
			name := strings.TrimSuffix(filepath.Base(c), ".conf")
			if named[name] {
				continue
			}
			if idx := gone[name]; len(idx) == 1 {
				// The entry of that gone project: one rm for both.
				it := &items[idx[0]]
				it.Detail += ", ssh entry"
				it.Hint += " " + hintPath(in.home, c)
				it.Paths = append(it.Paths, c)
				continue
			}
			items = append(items, Leftover{Item: Item{
				Status: Info, Label: "ssh entry " + name,
				Detail: "no machine or project of that name",
				Hint:   "rm " + hintPath(in.home, c),
			}, Kind: "ssh entry", Paths: []string{c}})
		}
	}
	return items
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
			if key, ok := strings.CutSuffix(e.Name(), project.SettingsExt); ok {
				if k := get(key); k != nil {
					k.settings = filepath.Join(in.settings, e.Name())
				}
			} else if key, ok := cutAny(e.Name(), ".rules", ".blocked", ".ask", ".ask.lock"); ok {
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
