package main

// vmchamp self uninstall: everything vmchamp keeps on this host, of
// this setup (its config, cache and data dirs: VMCHAMP_DIR or the XDG
// dirs), after showing it with sizes and asking for the word. Not the
// binary itself.

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
)

// uninstallWord is what the user types to agree.
const uninstallWord = "uninstall"

// selfUninstallFlags returns the flag set of self uninstall and its
// --stop, --keep-homes and --yes.
func selfUninstallFlags() (fl *flag.FlagSet, stop, keepHomes, yes *bool) {
	fl = newFlags("self uninstall")
	stop = fl.Bool("stop", false, "stop and remove running machines too (else it refuses)")
	keepHomes = fl.Bool("keep-homes", false, "keep the machines' homes on the host (your files in them,\na cloned repo)")
	yes = fl.Bool("yes", false, "remove it all without asking (for scripts, without a\nterminal too)")
	return fl, stop, keepHomes, yes
}

// pathItem is a file or dir uninstall removes or keeps.
type pathItem struct {
	path string
	size int64
	note string
}

// imageSet are the images and boot volumes of this setup on one engine.
type imageSet struct {
	engine string // its endpoint, for the list
	imgs   []engine.OwnImage
	vols   []string
	cli    *docker.Client
}

// uninstallPlan is what self uninstall removes, found before it asks.
type uninstallPlan struct {
	home      string
	machines  []engine.Machine // of this setup
	running   []string         // their names, of those running
	images    []imageSet
	unreached []string // engines of recorded bases that do not answer: their images stay
	builder   bool
	builderSz int64
	dirs      []pathItem // vmchamp's own dirs (or what of them goes)
	kept      []pathItem // the homes, with --keep-homes
	clones    []string   // homes that hold a cloned repo
	sshFiles  []string   // entries of this setup's machines in ~/.ssh/vmchamp
	sshDir    bool       // ~/.ssh/vmchamp goes whole (nothing of another setup in it), and the Include
	sshExists bool       // there is a ~/.ssh/vmchamp
	sshOthers []string   // entries kept, of another setup
	include   bool       // ~/.ssh/config has vmchamp's Include
	bridges   []string   // bridge lock files of this setup (stopped first)
	comps     []compItem // what vmchamp completion --install made
	notes     []string   // what it does not remove, and how to
}

// ownDirs are vmchamp's dirs of this setup, each checked to be vmchamp's
// own (named vmchamp, or a sub dir of VMCHAMP_DIR): a dir another
// program shares never goes. With keepHomes the data dir's entries but
// the homes, which are kept.
func ownDirs(keepHomes bool) (remove, keep []string, err error) {
	root, err := project.Root()
	if err != nil {
		return nil, nil, err
	}
	var dirs []string
	for _, f := range []func() (string, error){project.ConfigDir, project.CacheDir, project.DataDir} {
		d, err := f()
		if err != nil {
			return nil, nil, err
		}
		d = filepath.Clean(d)
		if filepath.Base(d) != "vmchamp" && (root == "" || filepath.Dir(d) != root) {
			return nil, nil, fmt.Errorf("%s does not look like vmchamp's own dir: not removing it", d)
		}
		dirs = append(dirs, d)
	}
	data := dirs[2]
	if !keepHomes {
		return dirs, nil, nil
	}
	homes, err := project.HomesDir()
	if err != nil {
		return nil, nil, err
	}
	remove = dirs[:2]
	ents, err := os.ReadDir(data)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	for _, e := range ents {
		p := filepath.Join(data, e.Name())
		if p == filepath.Clean(homes) {
			keep = append(keep, p)
			continue
		}
		remove = append(remove, p)
	}
	return remove, keep, nil
}

// planUninstall finds what self uninstall removes.
func planUninstall(ctx context.Context, home string, keepHomes bool) (*uninstallPlan, error) {
	pl := &uninstallPlan{home: home}
	settingsDir, err := project.SettingsDir()
	if err != nil {
		return nil, err
	}

	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, msErr, cErr := installedMachines(mctx)
	cancel()
	if msErr != nil {
		return nil, msErr
	}
	if cErr != nil && !errors.Is(cErr, engine.ErrNoEngine) {
		// Its containers would be left, and their homes and settings go.
		return nil, fmt.Errorf("the containers: %w (vmchamp self uninstall needs to see them)", cErr)
	}
	for _, m := range ms {
		if !engine.OwnMachine(&m, settingsDir) {
			continue // another setup's, another user's
		}
		if project.NameOf(m.Name) == m.Name {
			continue // not a project's
		}
		pl.machines = append(pl.machines, m)
		if m.Running() {
			pl.running = append(pl.running, project.NameOf(m.Name))
		}
	}

	// The images of the bases this setup recorded, by engine.
	bases, _ := engine.Bases()
	registerSavedEngines()
	clis := map[string]*docker.Client{}
	descs := map[string]string{}
	for _, ep := range engine.KnownEndpoints() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cli, err := engine.NewClientAt(cctx, ep)
		if err == nil {
			if id, err := engine.EngineID(cli); err == nil && clis[id] == nil {
				clis[id], descs[id] = cli, ep.Host
			}
		}
		cancel()
	}
	for _, id := range slices.Sorted(maps.Keys(bases)) {
		cli := clis[id]
		if cli == nil {
			if !isBuilderEngine(id, bases[id]) {
				pl.unreached = append(pl.unreached, id)
			}
			continue
		}
		imgs, err := engine.OwnImages(ctx, cli, bases[id])
		if err != nil {
			return nil, fmt.Errorf("the images of %s: %w", descs[id], err)
		}
		vols, _ := engine.BootVolumes(ctx, cli)
		if len(imgs) > 0 || len(vols) > 0 {
			pl.images = append(pl.images, imageSet{engine: descs[id], imgs: imgs, vols: vols, cli: cli})
		}
	}
	if pl.builder = engine.HasQBuilder(); pl.builder {
		pl.builderSz = engine.QBuilderUsage()
	}

	remove, keep, err := ownDirs(keepHomes)
	if err != nil {
		return nil, err
	}
	for _, d := range remove {
		if _, err := os.Lstat(d); err == nil {
			pl.dirs = append(pl.dirs, pathItem{path: d, size: engine.TreeUsage(d)})
		}
	}
	homes, _ := project.HomesDir()
	for _, d := range keep {
		pl.kept = append(pl.kept, pathItem{path: d, size: engine.TreeUsage(d)})
	}
	if ents, err := os.ReadDir(homes); err == nil {
		for _, e := range ents {
			if hasClone(filepath.Join(homes, e.Name())) {
				pl.clones = append(pl.clones, e.Name())
			}
		}
	}
	if cache, err := project.ProjectsCacheDir(); err == nil {
		pl.bridges, _ = filepath.Glob(filepath.Join(cache, "*.bridge.lock"))
	}

	pl.planSSH(settingsDir)
	if state, err := runcfg.CheckInclude(home); err == nil && state != runcfg.IncludeMissing {
		pl.include = true
	}
	if _, err := os.Stat(engine.AppArmorProfileFile); err == nil {
		pl.notes = append(pl.notes, "AppArmor profile "+engine.AppArmorProfileFile+" (root's): sudo apparmor_parser -R "+engine.AppArmorProfileFile+" && sudo rm "+engine.AppArmorProfileFile)
	}
	for _, c := range allCompletions(ctx, home) {
		if c.manual != "" {
			pl.notes = append(pl.notes, "the vmchamp lines of the "+c.shell+" completion in "+tildeHome(c.manual, home)+" ("+tildeHome(c.path, home)+" links to it): remove them yourself")
			continue
		}
		pl.comps = append(pl.comps, c)
	}
	pl.notes = append(pl.notes, binaryNote(ctx))
	return pl, nil
}

// isBuilderEngine tells whether id, an engine of recorded bases, is
// the builder vm's: its images go with its data disk. Its records name
// the builder (Via) for vm bases.
func isBuilderEngine(id string, refs map[string]engine.Base) bool {
	for _, b := range refs {
		if b.Via == engine.ViaBuilder {
			return true
		}
	}
	return false
}

// planSSH finds the ssh entries of this setup's projects in
// ~/.ssh/vmchamp: those named as the projects with settings here or
// a machine of this setup. The dir goes whole (and the Include) only if
// nothing else is in it but the key.
func (pl *uninstallPlan) planSSH(settingsDir string) {
	names := map[string]bool{}
	for _, m := range pl.machines {
		names[project.NameOf(m.Name)] = true
	}
	confs, _ := filepath.Glob(filepath.Join(settingsDir, "*.conf"))
	for _, c := range confs {
		names[settingsName(c)] = true
	}
	dir := runcfg.SSHDir(pl.home)
	ents, err := os.ReadDir(dir)
	pl.sshDir = true // nothing of another setup in it: the Include goes too
	if err != nil {
		return
	}
	pl.sshExists = true
	for _, e := range ents {
		n := e.Name()
		base := strings.TrimSuffix(strings.TrimSuffix(n, ".conf"), ".known_hosts")
		switch {
		case base != n && names[base]:
			pl.sshFiles = append(pl.sshFiles, filepath.Join(dir, n))
		case strings.HasSuffix(n, ".conf"):
			pl.sshDir = false
			pl.sshOthers = append(pl.sshOthers, base)
		case strings.HasSuffix(n, ".known_hosts"):
			// another's host key: kept with its entry
			pl.sshDir = false
		}
	}
}

// settingsName is the machine name of the project whose settings file
// is path: its name= line, else the name of its key (name-<8 hex>).
func settingsName(path string) string {
	if b, err := os.ReadFile(path); err == nil {
		for l := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "name="); ok && v != "" {
				return v
			}
		}
	}
	key := strings.TrimSuffix(filepath.Base(path), ".conf")
	if i := strings.LastIndex(key, "-"); i > 0 {
		return key[:i]
	}
	return key
}

// binaryNote says how to remove this vmchamp itself, which uninstall
// leaves: by its package manager, else rm.
func binaryNote(ctx context.Context) string {
	exe, err := os.Executable()
	if err != nil {
		return "this vmchamp itself: remove its binary"
	}
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		path = exe
	}
	if o := upgrade.PackageOwner(ctx, exe, path); o != nil {
		pkg := cmp.Or(o.Package, "vmchamp")
		return "this vmchamp itself (" + path + "): installed by " + o.Manager + ", remove the package " + pkg + " with it"
	}
	return "this vmchamp itself: rm " + path
}

// total is what pl frees on the host's disks: its dirs, the builder,
// the images.
func (pl *uninstallPlan) total() int64 {
	var n int64
	for _, d := range pl.dirs {
		n += d.size
	}
	for _, s := range pl.images {
		for _, i := range s.imgs {
			n += i.Size
		}
	}
	return n
}

// lines is the list self uninstall shows before it asks: what goes, with
// sizes, then what stays.
func (pl *uninstallPlan) lines() []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, "    "+fmt.Sprintf(f, a...)) }
	out = append(out, "vmchamp self uninstall removes:")
	if len(pl.machines) > 0 {
		var names []string
		for _, m := range pl.machines {
			n := project.NameOf(m.Name) + " (" + m.Backend
			if m.Running() {
				n += ", running"
			}
			names = append(names, n+")")
		}
		add("%d %s: %s", len(pl.machines), plural(len(pl.machines), "machine"), strings.Join(names, ", "))
	}
	for _, s := range pl.images {
		for _, i := range s.imgs {
			add("image %s %s, %s %s", shortID(i.ID), i.What, ui.Bytes(i.Size), ui.Dim("on "+s.engine))
		}
		if len(s.vols) > 0 {
			add("%d %s %s", len(s.vols), plural(len(s.vols), "boot volume"), ui.Dim("on "+s.engine))
		}
	}
	if pl.builder {
		add("the builder vm %s, %s %s", engine.QBuilderName, ui.Bytes(pl.builderSz), ui.Dim("(in the cache dir)"))
	}
	for _, d := range pl.dirs {
		add("%s, %s", tildeHome(d.path, pl.home), ui.Bytes(d.size))
	}
	if len(pl.clones) > 0 && len(pl.kept) == 0 {
		add("%s %s", ui.Yellow("with the homes, cloned repos:"), strings.Join(pl.clones, ", ")+" (push them first, or --keep-homes)")
	}
	switch {
	case pl.sshDir && pl.sshExists:
		add("%s (vmchamp's ssh key and entries)", tildeHome(runcfg.SSHDir(pl.home), pl.home))
	case len(pl.sshFiles) > 0:
		add("%d %s in %s", len(pl.sshFiles), plural(len(pl.sshFiles), "ssh file"), tildeHome(runcfg.SSHDir(pl.home), pl.home))
	}
	if pl.include && pl.sshDir {
		add("the Include line in ~/.ssh/config (the file too if nothing else is in it)")
	}
	for _, c := range pl.comps {
		add("the %s completion: %s", c.shell, c.describe(pl.home))
	}
	out = append(out, fmt.Sprintf("    %s", ui.Bold("in all about "+ui.Bytes(pl.total()))))
	var kept []string
	for _, k := range pl.kept {
		kept = append(kept, tildeHome(k.path, pl.home)+" ("+ui.Bytes(k.size)+", --keep-homes)")
	}
	if !pl.sshDir && len(pl.sshOthers) > 0 {
		kept = append(kept, tildeHome(runcfg.SSHDir(pl.home), pl.home)+" and the Include: entries of another vmchamp setup ("+strings.Join(pl.sshOthers, ", ")+")")
	}
	for _, u := range pl.unreached {
		kept = append(kept, "the images of the engine "+u+": it does not answer")
	}
	kept = append(kept, pl.notes...)
	if len(kept) > 0 {
		out = append(out, "it leaves:")
		for _, k := range kept {
			add("%s", k)
		}
	}
	return out
}

// selfUninstall is vmchamp self uninstall [--stop] [--keep-homes]
// [--yes]: all that this setup of vmchamp keeps on this host, after
// showing it with sizes and asking for the word uninstall (--yes: not).
// Running machines refuse it, unless --stop. vmchamp's containers,
// images and volumes of an engine go only if this setup made them
// (engine.OwnContainer, engine.OwnImages), never by a label alone.
func selfUninstall(ctx context.Context, args []string) error {
	fl, stop, keepHomes, yes := selfUninstallFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	engine.SetLockOwner("self uninstall")
	pl, err := planUninstall(ctx, home, *keepHomes)
	if err != nil {
		return err
	}
	return runUninstall(ctx, pl, *stop, *yes, ui.Interactive(), stdin, os.Stdout)
}

// runUninstall shows pl, asks on in and out (unless yes) and removes it.
func runUninstall(ctx context.Context, pl *uninstallPlan, stop, yes, interactive bool, in *bufio.Reader, out io.Writer) error {
	if len(pl.running) > 0 && !stop {
		return fmt.Errorf("%s %s: stop %s first (vmchamp stop), or vmchamp self uninstall --stop", strings.Join(pl.running, ", "), plural2(len(pl.running), "runs", "run"), plural2(len(pl.running), "it", "them"))
	}
	for _, l := range pl.lines() {
		fmt.Fprintln(out, l)
	}
	if !yes {
		if !interactive {
			return errors.New("no terminal to ask: vmchamp self uninstall --yes removes it without asking")
		}
		a, err := ui.Ask(ctx, in, out, fmt.Sprintf("this removes all of the above, for good; type %s to go on:", ui.Bold(uninstallWord)), "no")
		if err != nil {
			return err
		}
		if strings.TrimSpace(a) != uninstallWord {
			fmt.Fprintln(out, "nothing removed")
			return nil
		}
	}
	return pl.remove(ctx, out)
}

// plural2 is one if n is 1, else many.
func plural2(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// remove removes what pl lists, under every engine's lock (as rm --all):
// the bridges, the machines, the images (layers first), the builder,
// the dirs, the ssh files and the Include. It goes on past a failure and
// says which parts failed at the end.
func (pl *uninstallPlan) remove(ctx context.Context, out io.Writer) error {
	task := ui.NewTask("self uninstall", time.Now())
	defer task.Stop()
	unlock, err := engine.LockAll(ctx, task.Log())
	if err != nil {
		return err
	}
	defer unlock()
	var failed []string
	fail := func(what string, err error) {
		task.Warn("%s: %v", what, err)
		failed = append(failed, what)
	}
	task.Phase("stopping the bridges")
	for _, l := range pl.bridges {
		if err := bridge.Stop(l); err != nil {
			fail("bridge "+filepath.Base(l), err)
		}
	}
	task.Phase("removing the machines")
	for _, m := range pl.machines {
		if err := engine.BackendOf(&m).Down(ctx, task.Log(), m.Name); err != nil {
			fail("machine "+project.NameOf(m.Name), err)
		}
	}
	task.Phase("removing the images")
	for _, s := range pl.images {
		imgs := slices.Clone(s.imgs)
		// Layers first: they are built on the bases.
		slices.SortStableFunc(imgs, func(a, b engine.OwnImage) int {
			return boolInt(strings.HasPrefix(a.What, "base")) - boolInt(strings.HasPrefix(b.What, "base"))
		})
		for _, i := range imgs {
			if err := engine.RemoveOwnImage(ctx, s.cli, i); err != nil {
				fail("image "+shortID(i.ID), err)
			}
		}
		for _, v := range s.vols {
			if err := engine.RemoveVolume(ctx, s.cli, v); err != nil {
				fail("volume "+v, err)
			}
		}
	}
	if pl.builder {
		task.Phase("removing the builder vm")
		if err := engine.DeleteQBuilder(ctx); err != nil {
			fail("the builder vm", err)
		}
	}
	task.Phase("removing the files")
	for _, d := range pl.dirs {
		if err := removeHome(ctx, d.path); err != nil {
			fail(tildeHome(d.path, pl.home), err)
		}
	}
	if pl.sshDir {
		if err := os.RemoveAll(runcfg.SSHDir(pl.home)); err != nil {
			fail("~/.ssh/vmchamp", err)
		}
		if pl.include {
			if _, err := runcfg.RemoveInclude(pl.home); err != nil {
				fail("the Include in ~/.ssh/config", err)
			}
		}
	} else {
		for _, f := range pl.sshFiles {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fail(tildeHome(f, pl.home), err)
			}
		}
	}
	for _, c := range pl.comps {
		if err := c.remove(); err != nil {
			fail("the "+c.shell+" completion", err)
		}
	}
	if root, err := project.Root(); err == nil && root != "" {
		os.Remove(root) // VMCHAMP_DIR, if nothing else is in it
	}
	task.Stop()
	if len(failed) > 0 {
		return fmt.Errorf("not removed: %s", strings.Join(failed, ", "))
	}
	fmt.Fprintf(out, "removed vmchamp's files%s\n", ui.Aside(ui.Bytes(pl.total())))
	for _, n := range pl.notes {
		fmt.Fprintln(out, ui.Dim("left: "+n))
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
