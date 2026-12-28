package main

// vmchamp self uninstall removes everything this setup keeps on the host
// (config, cache and data dirs), but not the binary itself.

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
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/sshagent"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

const uninstallWord = "uninstall"

func selfUninstallFlags() (fl *flag.FlagSet, stop, keepHomes, yes *bool) {
	fl = newFlags("self uninstall")
	stop = fl.Bool("stop", false, "stop and remove running machines too")
	keepHomes = fl.Bool("keep-homes", false, "keep the machines' homes on the host")
	yes = fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "")
	return fl, stop, keepHomes, yes
}

type pathItem struct {
	path string
	size int64
	note string
}

// imageSet is this setup's images and boot volumes on one engine.
type imageSet struct {
	engine string // its endpoint, for the list
	imgs   []engine.OwnImage
	vols   []string
	cli    *docker.Client
}

// uninstallPlan is collected before asking, so the user sees all of it.
type uninstallPlan struct {
	home      string
	machines  []engine.Machine // of this setup
	running   []string         // their names, of those running
	images    []imageSet
	unreached []string // engines of recorded bases that do not answer: their images stay
	builder   bool
	builderSz int64
	// oldBuilder is the builder vm of an earlier vmchamp, if there.
	oldBuilder engine.OldQBuilder
	hasOld     bool
	dirs       []pathItem         // vmchamp's own dirs (or what of them goes)
	kept       []pathItem         // the homes, with --keep-homes
	clones     []string           // homes that hold a cloned repo
	ssh        runcfg.Setup       // this setup's entries dir and Include line (zero: the default setup's)
	sshFiles   []string           // entries of this setup's machines in its entries dir
	sshDir     bool               // the entries dir goes whole (nothing of another setup in it), and its Include
	sshExists  bool               // there is an entries dir
	sshKey     bool               // another setup's whose subdir goes: ~/.ssh/vmchamp (the key) goes too, nothing else uses it
	sshOthers  []string           // entries kept, of another setup
	sshNames   map[string]bool    // this setup's machines, for scanSSH
	include    bool               // ~/.ssh/config has this setup's Include
	bridges    []string           // bridge lock files of this setup (stopped first)
	comps      []compItem         // what vmchamp completion --install made
	agent      *sshagent.Upstream // the vmchamp ssh agent of this setup, if it runs (stopped)
	agentKeys  int                // the keys it holds
	notes      []string           // what it does not remove, and how to
}

// ownDirs returns this setup's dirs, each checked to be vmchamp's own
// (named vmchamp, or under VMCHAMP_DIR) so a shared dir is never removed.
// With keepHomes, the data dir's entries except the homes.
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
			return nil, nil, fmt.Errorf("%s does not look like a dir of vmchamp: not removing it", d)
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
		// Else its containers would be orphaned while their homes and settings go.
		return nil, fmt.Errorf("cannot list the container machines: %w", cErr)
	}
	for _, m := range ms {
		if !engine.OwnMachine(&m, rulesDirs()...) {
			continue // another setup's, another user's
		}
		if project.NameOf(m.Name) == m.Name {
			continue // not a project's
		}
		pl.machines = append(pl.machines, m)
		if m.Alive() {
			pl.running = append(pl.running, project.NameOf(m.Name))
		}
	}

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
	pl.oldBuilder, pl.hasOld = engine.FindOldQBuilder()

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

	pl.planAgent()
	pl.planSSH(settingsDir)
	if state, err := runcfg.CheckInclude(home, pl.sshSetup().Include); err == nil && state != runcfg.IncludeMissing {
		pl.include = true
	}
	if _, err := os.Stat(usb.RuleFile); err == nil {
		pl.notes = append(pl.notes, "USB devices' udev rule "+usb.RuleFile+" (root's, maybe other users' too): "+usb.RuleRemoveHelp)
	}
	if usb.HelperInstalled() {
		pl.notes = append(pl.notes, "the USB helper (root's): "+strings.ReplaceAll(helperHelp(helperRemoveSteps()), "\n", " && "))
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

// isBuilderEngine tells whether id is the builder vm's engine, whose images
// go with its data disk.
func isBuilderEngine(id string, refs map[string]engine.Base) bool {
	for _, b := range refs {
		if b.Via == engine.ViaBuilder {
			return true
		}
	}
	return false
}

// sshSetup is pl.ssh, the default setup's if unset.
func (pl *uninstallPlan) sshSetup() runcfg.Setup {
	if pl.ssh.Dir == "" {
		return runcfg.SetupOf(pl.home, "")
	}
	return pl.ssh
}

// planSSH finds this setup's entries (runcfg.Setup: the default setup's
// in ~/.ssh/vmchamp, another's in a subdir of it). The entries dir and
// its Include go only if nothing of another setup is in it; the default
// dir takes vmchamp's key with it, another setup's leaves it.
func (pl *uninstallPlan) planSSH(settingsDir string) {
	names := map[string]bool{}
	for _, m := range pl.machines {
		names[project.NameOf(m.Name)] = true
	}
	confs, _ := filepath.Glob(filepath.Join(settingsDir, "*"+project.SettingsExt))
	for _, c := range confs {
		names[settingsName(c)] = true
	}
	if pl.ssh.Dir == "" {
		cfg, _ := project.ConfigDir()
		pl.ssh = runcfg.SetupOf(pl.home, cfg)
	}
	pl.sshNames = names
	pl.scanSSH()
}

// scanSSH is planSSH's look at the entries dir, for the machines
// pl.sshNames.
func (pl *uninstallPlan) scanSSH() {
	names := pl.sshNames
	pl.sshFiles, pl.sshOthers, pl.sshKey, pl.sshExists = nil, nil, false, false
	dir := pl.ssh.Dir
	ents, err := os.ReadDir(dir)
	pl.sshDir = true // nothing of another setup in it: the Include goes too
	if err != nil {
		return
	}
	pl.sshExists = true
	pl.sshKey = runcfg.KeyOnlyFor(pl.home, pl.ssh)
	others := runcfg.OtherSetups(pl.home, pl.ssh)
	if !pl.ssh.Own && len(others) > 0 {
		// Other setups' entries in subdirs: the dir and the key stay.
		pl.sshDir = false
		pl.sshOthers = append(pl.sshOthers, others...)
	}
	for _, e := range ents {
		n := e.Name()
		base := strings.TrimSuffix(strings.TrimSuffix(n, ".conf"), ".known_hosts")
		switch {
		case e.IsDir() || pl.ssh.Own && runcfg.IsSetupMark(n):
			// another setup's subdir (above), or this one's mark
		case base != n && names[base]:
			pl.sshFiles = append(pl.sshFiles, filepath.Join(dir, n))
		case strings.HasSuffix(n, ".conf"):
			pl.sshDir = false
			pl.sshOthers = append(pl.sshOthers, base)
		case strings.HasSuffix(n, ".known_hosts"):
			// another setup's host key: kept with its entry
			pl.sshDir = false
		}
	}
}

// recheckSSH plans the ssh part again (scanSSH): what was to go whole
// (the entries dir, the key) goes only if it still may; else only this
// setup's own entries go.
func (pl *uninstallPlan) recheckSSH() {
	if pl.ssh.Dir == "" || pl.sshNames == nil {
		return
	}
	now := uninstallPlan{home: pl.home, ssh: pl.ssh, sshNames: pl.sshNames}
	now.scanSSH()
	pl.sshDir = pl.sshDir && now.sshDir
	pl.sshKey = pl.sshKey && now.sshKey
	pl.sshFiles = now.sshFiles
}

// settingsName is the machine name for a settings file: its saved name,
// else from its file name (name-<8 hex>).
func settingsName(path string) string {
	if b, err := os.ReadFile(path); err == nil {
		if v := settings.Peek(b, "name"); v != "" {
			return v
		}
	}
	key := strings.TrimSuffix(filepath.Base(path), project.SettingsExt)
	if i := strings.LastIndex(key, "-"); i > 0 {
		return key[:i]
	}
	return key
}

// binaryNote says how to remove the binary, which uninstall leaves.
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

// planAgent finds the vmchamp ssh agent of this setup, if it answers.
func (pl *uninstallPlan) planAgent() {
	if up, err := sshUpstream(); err == nil {
		if keys, err := up.Keys(); err == nil {
			pl.agent, pl.agentKeys = &up, len(keys)
		}
	}
}

// agentLoaded says how many keys the vmchamp ssh agent held.
func (pl *uninstallPlan) agentLoaded() string {
	if pl.agentKeys == 0 {
		return "no key loaded"
	}
	return fmt.Sprintf("%d %s loaded", pl.agentKeys, plural(pl.agentKeys, "key"))
}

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

func (pl *uninstallPlan) lines() []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, "    "+fmt.Sprintf(f, a...)) }
	out = append(out, "this removes:")
	if len(pl.machines) > 0 {
		var names []string
		for _, m := range pl.machines {
			n := project.NameOf(m.Name) + " (" + m.Backend
			if m.Alive() {
				n += ", " + m.State
			}
			if isLoginMachine(&m) {
				n += ", the logins of vmchamp auth"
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
		add("the builder vm %s, %s", engine.QBuilderName, ui.Bytes(pl.builderSz))
	}
	if pl.hasOld {
		add("the old builder vm %s, %s", pl.oldBuilder.Name, ui.Bytes(pl.oldBuilder.Size))
	}
	for _, d := range pl.dirs {
		add("%s, %s", tildeHome(d.path, pl.home), ui.Bytes(d.size))
	}
	if len(pl.clones) > 0 && len(pl.kept) == 0 {
		add("%s%s", ui.Yellow("cloned repos in the homes: "+strings.Join(pl.clones, ", ")), ui.Aside("push them first, or use --keep-homes"))
	}
	switch {
	case pl.sshDir && pl.sshExists && pl.sshKey:
		add("%s (the ssh entries of this setup, and the vmchamp ssh key in %s: nothing else uses it)", tildeHome(pl.sshSetup().Dir, pl.home), tildeHome(runcfg.SSHDir(pl.home), pl.home))
	case pl.sshDir && pl.sshExists && pl.sshSetup().Own:
		add("%s (the ssh entries of this setup)", tildeHome(pl.sshSetup().Dir, pl.home))
	case pl.sshDir && pl.sshExists:
		add("%s (the vmchamp ssh key and entries)", tildeHome(pl.sshSetup().Dir, pl.home))
	case len(pl.sshFiles) > 0:
		add("%d %s in %s", len(pl.sshFiles), plural(len(pl.sshFiles), "ssh file"), tildeHome(pl.sshSetup().Dir, pl.home))
	}
	if pl.include && pl.sshDir {
		add("the Include line in ~/.ssh/config (the file too if nothing else is in it)")
	}
	for _, c := range pl.comps {
		add("the %s completion: %s", c.shell, c.describe(pl.home))
	}
	if pl.agent != nil {
		add("the vmchamp ssh agent%s", ui.Aside(pl.agentLoaded()))
	}
	out = append(out, fmt.Sprintf("    %s", ui.Bold("in all about "+ui.Bytes(pl.total()))))
	var kept []string
	for _, k := range pl.kept {
		kept = append(kept, tildeHome(k.path, pl.home)+" ("+ui.Bytes(k.size)+", --keep-homes)")
	}
	if !pl.sshDir && len(pl.sshOthers) > 0 {
		kept = append(kept, tildeHome(pl.sshSetup().Dir, pl.home)+" and its Include"+ui.Aside("another vmchamp setup uses them ("+strings.Join(pl.sshOthers, ", ")+")"))
	}
	for _, u := range pl.unreached {
		kept = append(kept, "the images of the engine "+u+": it does not answer")
	}
	kept = append(kept, pl.notes...)
	if len(kept) > 0 {
		out = append(out, "this keeps:")
		for _, k := range kept {
			add("%s", k)
		}
	}
	return out
}

// selfUninstall refuses while machines run, unless --stop. Containers,
// images and volumes go only if this setup made them (engine.OwnContainer,
// engine.OwnImages), never by a label alone.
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

func runUninstall(ctx context.Context, pl *uninstallPlan, stop, yes, interactive bool, in *bufio.Reader, out io.Writer) error {
	if len(pl.running) > 0 && !stop {
		return fmt.Errorf("%s still %s: vmchamp self uninstall --stop", strings.Join(pl.running, ", "), plural2(len(pl.running), "runs", "run"))
	}
	for _, l := range pl.lines() {
		fmt.Fprintln(out, l)
	}
	if !yes {
		if !interactive {
			return errors.New("no terminal to ask: vmchamp self uninstall --yes")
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

func plural2(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// remove holds every engine's lock (as rm --all) and keeps going past
// failures, listing them at the end.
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
	if pl.agent != nil {
		task.Phase("stopping the vmchamp ssh agent")
		if err := pl.agent.Stop(); err != nil {
			fail("the vmchamp ssh agent", err)
		}
	}
	task.Phase("removing the machines")
	for _, m := range pl.machines {
		if err := engine.BackendOf(&m).Down(ctx, task.Log(), m.Name); err != nil {
			fail("machine "+project.NameOf(m.Name), err)
		}
	}
	if len(pl.kept) == 0 {
		// Their notes are in the homes dir, which goes below.
		homes, _ := project.HomesDir()
		notes, _ := filepath.Glob(filepath.Join(homes, "*"+project.NixVolumeExt))
		for _, n := range notes {
			if err := engine.RemoveNixVolume(ctx, strings.TrimSuffix(n, project.NixVolumeExt)); err != nil {
				fail("a Nix store", err)
			}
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
	if pl.hasOld {
		task.Phase("removing the old builder vm")
		if err := engine.DeleteOldQBuilder(ctx); err != nil {
			fail("the old builder vm", err)
		}
	}
	task.Phase("removing the files")
	for _, d := range pl.dirs {
		if err := removeHome(ctx, d.path); err != nil {
			fail(tildeHome(d.path, pl.home), err)
		}
	}
	// Look again right before: another setup may have made entries
	// (and use the key) while the question waited or machines stopped.
	pl.recheckSSH()
	if pl.sshDir {
		dir := pl.sshSetup().Dir
		if pl.sshKey {
			dir = runcfg.SSHDir(pl.home)
		}
		if err := os.RemoveAll(dir); err != nil {
			fail(tildeHome(dir, pl.home), err)
		}
		if pl.include {
			if _, err := runcfg.RemoveInclude(pl.home, pl.sshSetup().Include); err != nil {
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
	fmt.Fprintf(out, "removed the vmchamp files%s\n", ui.Aside(ui.Bytes(pl.total())))
	if pl.agent != nil {
		fmt.Fprintf(out, "stopped the vmchamp ssh agent%s\n", ui.Aside(pl.agentLoaded()))
	}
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
